package alerts

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/query"
)

// Runner checks due alerts. Several replicas can run one each: alerts are claimed with SKIP LOCKED.
type Runner struct {
	Store    *meta.Store
	NewQ     func(ctx context.Context, projectID string) *query.Q
	Notifier *Notifier
	// QueryCtx adds the same ClickHouse limits reports get (read-only, memory cap).
	QueryCtx func(ctx context.Context) context.Context
	AppURL   string // link in messages, e.g. https://app.example.com
	Now      func() time.Time
	// Enabled, when set, can switch checking off (the control panel); alerts stay saved and resume later.
	Enabled func() bool
	// Mail says email is configured (SMTP_*): alerts with email recipients queue a message for each.
	Mail bool
}

const (
	tickEvery  = 30 * time.Second
	claimLease = 10 * time.Minute
	retryAfter = 10 * time.Minute // when a check itself fails (ClickHouse down, bad definition)
)

func (r *Runner) Run(ctx context.Context) {
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		if err := r.Tick(ctx); err != nil && ctx.Err() == nil {
			log.Printf("alerts: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick checks every alert that is due.
func (r *Runner) Tick(ctx context.Context) error {
	if r.Enabled != nil && !r.Enabled() {
		return nil
	}
	for {
		due, err := r.Store.ClaimDueAlerts(ctx, 20, claimLease)
		if err != nil {
			return err
		}
		for _, a := range due {
			r.check(ctx, a)
		}
		if len(due) < 20 {
			return nil
		}
	}
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

func (r *Runner) check(ctx context.Context, a meta.Alert) {
	def, err := Parse(a.Definition)
	if err != nil {
		r.record(ctx, a, a.State, nil, nil, "invalid definition: "+err.Error(), r.now().Add(time.Hour))
		return
	}
	qctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if r.QueryCtx != nil {
		qctx = r.QueryCtx(qctx)
	}
	c, err := Evaluate(qctx, r.NewQ(qctx, a.ProjectID), def, r.now())
	if err != nil {
		r.record(ctx, a, a.State, nil, nil, err.Error(), r.now().Add(retryAfter))
		return
	}
	state := "ok"
	if c.Breached {
		state = "firing"
	}
	value := c.Value
	if state != a.State {
		kind := "firing"
		if state == "ok" {
			kind = "resolved"
		}
		sendErr := r.Notify(ctx, a, def, kind, c)
		ev := meta.AlertEvent{State: kind, Value: &value, Baseline: c.Baseline, Delivered: sendErr == nil}
		if sendErr != nil {
			ev.Error = sendErr.Error()
			log.Printf("alert %s: webhook: %v", a.ID, sendErr)
		}
		if err := r.Store.AddAlertEvent(ctx, a.ID, ev); err != nil {
			log.Printf("alert %s: history: %v", a.ID, err)
		}
	}
	r.record(ctx, a, state, &value, c.Baseline, "", c.Next)
}

func (r *Runner) record(ctx context.Context, a meta.Alert, state string, value, baseline *float64, errText string, next time.Time) {
	if err := r.Store.RecordAlertCheck(ctx, a.ID, state, value, baseline, errText, next); err != nil {
		log.Printf("alert %s: saving the check: %v", a.ID, err)
	}
}

// Notify sends one message for an alert (kind: firing, resolved or test).
func (r *Runner) Notify(ctx context.Context, a meta.Alert, def Definition, kind string, c *Check) error {
	project := a.ProjectID
	if p, err := r.Store.Project(ctx, a.ProjectID); err == nil {
		project = p.Name
	}
	when := c.Start.Format("Jan 2 15:04") + "–" + c.End.Format("15:04 MST")
	if def.Window == "day" {
		when = c.Start.Format("Mon Jan 2")
	}
	value := num(c.Value)
	if c.Baseline != nil {
		value += " (usual " + num(*c.Baseline) + ")"
	}
	var text string
	switch kind {
	case "firing":
		text = fmt.Sprintf("Alert: %s. %s: %s, %s.", a.Name, capitalize(def.Describe()), value, when)
	case "resolved":
		text = fmt.Sprintf("Resolved: %s. Back to %s, %s.", a.Name, value, when)
	default:
		text = fmt.Sprintf("Test from infoOverload: %s would report %s for %s. Condition: %s.", a.Name, value, when, def.Describe())
	}
	text += " Project: " + project + "."
	if r.AppURL != "" {
		text += " " + r.AppURL
	}
	m := Message{Text: text, Alert: Payload{
		ID: a.ID, Name: a.Name, Project: project, State: kind, Condition: def.Describe(),
		Value: c.Value, Baseline: c.Baseline, Threshold: def.Threshold, From: c.Start, To: c.End, URL: r.AppURL,
	}}
	var errs []error
	if a.WebhookURL != "" {
		sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		if err := r.Notifier.Send(sctx, a.WebhookURL, m); err != nil {
			errs = append(errs, fmt.Errorf("webhook: %w", err))
		}
		cancel()
	}
	if len(a.Emails) > 0 {
		if err := r.email(ctx, a, kind, project, text); err != nil {
			errs = append(errs, fmt.Errorf("email: %w", err))
		}
	}
	return errors.Join(errs...)
}

// email queues the alert's message for each recipient (sent by the mail loop, with retries).
func (r *Runner) email(ctx context.Context, a meta.Alert, kind, project, text string) error {
	if !r.Mail {
		return errors.New("email isn't set up on this server (SMTP_HOST, SMTP_FROM)")
	}
	subject := map[string]string{"firing": "Alert: ", "resolved": "Resolved: "}[kind]
	if subject == "" {
		subject = "Test alert: "
	}
	subject += a.Name + " (" + project + ")"
	body := text + "\n\nYou get this because you're a recipient of this alert in infoOverload. A project admin can change who gets it on the Alerts page."
	for _, to := range a.Emails {
		if err := r.Store.EnqueueEmail(ctx, "alert", to, subject, body, ""); err != nil {
			return err
		}
	}
	return nil
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	if c := s[0]; c >= 'a' && c <= 'z' {
		return string(c-32) + s[1:]
	}
	return s
}
