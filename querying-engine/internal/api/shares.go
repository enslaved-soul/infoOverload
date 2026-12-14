package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/query"
)

// ---- shared dashboards ----
//
// A share link shows one dashboard to anyone holding it, read-only. The viewer can only run that dashboard's own
// saved reports (by card id), never a query of their choosing, and can pick another time range from the presets.

type dashItem struct {
	ID     string          `json:"id"`
	Title  string          `json:"title"`
	Report json.RawMessage `json:"report"`
	// Text makes the card a written note (an answer saved from Ask AI) instead of a report.
	Text string `json:"text,omitempty"`
}

func (it dashItem) isText() bool { return it.Text != "" }

// sharedDashboardFor loads a dashboard and checks the caller's role in its project.
func (h *Handler) sharedDashboardFor(w http.ResponseWriter, r *http.Request, min string) (meta.Dashboard, *principal, bool) {
	if !h.usersOnly(w, r) {
		return meta.Dashboard{}, nil, false
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	d, err := h.meta.Dashboard(ctx, r.PathValue("id"))
	if err != nil {
		h.adminFail(w, err)
		return d, nil, false
	}
	p, ok := h.can(w, r, d.ProjectID, min)
	return d, p, ok
}

func (h *Handler) handleListShares(w http.ResponseWriter, r *http.Request) {
	d, _, ok := h.sharedDashboardFor(w, r, meta.ProjectEditor)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	list, err := h.meta.Shares(ctx, d.ID)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"shares": list})
}

func (h *Handler) handleCreateShare(w http.ResponseWriter, r *http.Request) {
	d, p, ok := h.sharedDashboardFor(w, r, meta.ProjectEditor)
	if !ok {
		return
	}
	token, hash, err := auth.NewToken()
	if err != nil {
		h.adminFail(w, err)
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	sh, err := h.meta.CreateShare(ctx, auth.NewID("sh_"), d.ID, hash, p.userID())
	if err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "dashboard.shared", d.Name, map[string]any{"project": d.ProjectID, "dashboard": d.ID, "share": sh.ID})
	// The token is shown once; only its hash is stored.
	writeJSON(w, map[string]any{"share": sh, "token": token})
}

func (h *Handler) handleDeleteShare(w http.ResponseWriter, r *http.Request) {
	if !h.usersOnly(w, r) {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	sh, err := h.meta.Share(ctx, r.PathValue("sid"))
	if err != nil {
		h.adminFail(w, err)
		return
	}
	p, ok := h.can(w, r, sh.ProjectID, meta.ProjectEditor)
	if !ok {
		return
	}
	if err := h.meta.DeleteShare(ctx, sh.ID); err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "dashboard.unshared", sh.DashboardID, map[string]any{"project": sh.ProjectID, "share": sh.ID})
	w.WriteHeader(http.StatusNoContent)
}

// sharedDashboard resolves a share token from the URL; unknown and revoked links look the same.
func (h *Handler) sharedDashboard(w http.ResponseWriter, r *http.Request) (meta.Dashboard, []dashItem, bool) {
	tok := r.PathValue("token")
	if tok == "" || len(tok) > 128 {
		http.Error(w, "this link doesn't work (it may have been turned off)", http.StatusNotFound)
		return meta.Dashboard{}, nil, false
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	d, _, err := h.meta.SharedDashboard(ctx, auth.HashToken(tok))
	if err != nil {
		if err == meta.ErrNotFound {
			http.Error(w, "this link doesn't work (it may have been turned off)", http.StatusNotFound)
		} else {
			h.adminFail(w, err)
		}
		return d, nil, false
	}
	var items []dashItem
	if err := json.Unmarshal(d.Items, &items); err != nil {
		h.adminFail(w, err)
		return d, nil, false
	}
	return d, items, true
}

func (h *Handler) handleSharedDashboard(w http.ResponseWriter, r *http.Request) {
	d, items, ok := h.sharedDashboard(w, r)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	p, err := h.meta.Project(ctx, d.ProjectID)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	notes, err := h.meta.Annotations(ctx, d.ProjectID, time.Now().AddDate(-2, 0, 0), time.Time{})
	if err != nil {
		notes = []meta.Annotation{}
	}
	for i := range notes {
		notes[i].Author = "" // emails stay private
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{
		"name": d.Name, "items": items, "annotations": notes,
		"project": map[string]string{"name": p.Name, "timezone": p.Timezone},
	})
}

// handleSharedQuery runs one card of a shared dashboard, optionally over another time range.
func (h *Handler) handleSharedQuery(w http.ResponseWriter, r *http.Request) {
	d, items, ok := h.sharedDashboard(w, r)
	if !ok {
		return
	}
	var item *dashItem
	for i := range items {
		if items[i].ID == r.PathValue("item") {
			item = &items[i]
		}
	}
	if item == nil {
		http.Error(w, "no such card on this dashboard", http.StatusNotFound)
		return
	}
	if item.isText() {
		http.Error(w, "this card is text; there is no report to run", http.StatusBadRequest)
		return
	}
	var b struct {
		Range string `json:"range"`
	}
	if r.ContentLength != 0 && !decode(w, r, &b) {
		return
	}
	req, saved, err := reportRequest(item.Report)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rng := saved.Range
	if b.Range != "" {
		rng = b.Range
	}
	ctx, cancel := h.analyticsCtx(r)
	defer cancel()
	q := h.NewQ(ctx, d.ProjectID)
	from, to, err := resolveRange(rng, time.Now(), q.Loc)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var result any
	err = retryOnMemoryPressure(ctx, func() (err error) {
		result, err = h.runQuery(ctx, q, req, from, to)
		return err
	})
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"type": req.Type, "from": from, "to": to, "result": result})
}

// ---- digests ----
//
// Like alerts, digests send data to an address someone types in, so project admins manage them.

type digestBody struct {
	Webhook       string   `json:"webhook_url"`
	Emails        []string `json:"emails"`         // recipients with an account here; nil keeps them on update
	RemoveWebhook bool     `json:"remove_webhook"` // on update: emails only
	Frequency     string   `json:"frequency"`
	Hour          int      `json:"hour"`
	Weekday       int      `json:"weekday"`
	Enabled       *bool    `json:"enabled"`
}

func (h *Handler) digestFromBody(w http.ResponseWriter, r *http.Request, projectID string, creating bool) (meta.Digest, bool) {
	var b digestBody
	if !decode(w, r, &b) {
		return meta.Digest{}, false
	}
	if b.Frequency != "daily" && b.Frequency != "weekly" {
		http.Error(w, "frequency must be daily or weekly", http.StatusBadRequest)
		return meta.Digest{}, false
	}
	if b.Hour < 0 || b.Hour > 23 || b.Weekday < 0 || b.Weekday > 6 {
		http.Error(w, "hour must be 0-23 and weekday 0-6", http.StatusBadRequest)
		return meta.Digest{}, false
	}
	b.Webhook = strings.TrimSpace(b.Webhook)
	if h.alerts == nil || h.alerts.Notifier == nil {
		http.Error(w, "digests are not enabled on this server", http.StatusServiceUnavailable)
		return meta.Digest{}, false
	}
	if b.Webhook != "" || (creating && len(b.Emails) == 0) {
		if err := h.alerts.Notifier.CheckURL(b.Webhook); err != nil {
			if b.Webhook == "" && h.mailOn() {
				err = errors.New("add a webhook URL or email recipients")
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
			return meta.Digest{}, false
		}
	}
	enabled := b.Enabled == nil || *b.Enabled
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	emails, err := h.checkRecipients(ctx, b.Emails)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return meta.Digest{}, false
	}
	loc, _ := h.meta.ProjectZone(ctx, projectID)
	return meta.Digest{
		WebhookURL: b.Webhook, Emails: emails, ClearWebhook: b.RemoveWebhook && b.Webhook == "", Frequency: b.Frequency, Hour: b.Hour, Weekday: b.Weekday, Enabled: enabled,
		NextRunAt: meta.NextDigestRun(time.Now(), b.Frequency, b.Hour, b.Weekday, loc),
	}, true
}

func (h *Handler) handleListDigests(w http.ResponseWriter, r *http.Request) {
	d, _, ok := h.sharedDashboardFor(w, r, meta.ProjectAdmin)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	list, err := h.meta.Digests(ctx, d.ID)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"digests": list})
}

func (h *Handler) handleCreateDigest(w http.ResponseWriter, r *http.Request) {
	d, p, ok := h.sharedDashboardFor(w, r, meta.ProjectAdmin)
	if !ok {
		return
	}
	g, ok := h.digestFromBody(w, r, d.ProjectID, true)
	if !ok {
		return
	}
	g.ID, g.DashboardID = auth.NewID("dg_"), d.ID
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	g, err := h.meta.CreateDigest(ctx, g, p.userID())
	if err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "digest.created", d.Name, map[string]any{"project": d.ProjectID, "digest": g.ID, "frequency": g.Frequency, "webhook": g.WebhookHint})
	writeJSON(w, g)
}

// digestFor loads a digest and checks the caller administers its project.
func (h *Handler) digestFor(w http.ResponseWriter, r *http.Request) (meta.Digest, *principal, bool) {
	if !h.usersOnly(w, r) {
		return meta.Digest{}, nil, false
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	g, err := h.meta.Digest(ctx, r.PathValue("gid"))
	if err != nil {
		h.adminFail(w, err)
		return g, nil, false
	}
	p, ok := h.can(w, r, g.ProjectID, meta.ProjectAdmin)
	return g, p, ok
}

func (h *Handler) handleUpdateDigest(w http.ResponseWriter, r *http.Request) {
	old, p, ok := h.digestFor(w, r)
	if !ok {
		return
	}
	g, ok := h.digestFromBody(w, r, old.ProjectID, false)
	if !ok {
		return
	}
	emails := old.Emails
	if g.Emails != nil {
		emails = g.Emails
	}
	if !((old.WebhookURL != "" && !g.ClearWebhook) || g.WebhookURL != "") && len(emails) == 0 {
		http.Error(w, "a digest needs a webhook or email recipients", http.StatusBadRequest)
		return
	}
	g.ID = old.ID
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	g, err := h.meta.UpdateDigest(ctx, g)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "digest.updated", old.DashboardID, map[string]any{"project": g.ProjectID, "digest": g.ID})
	writeJSON(w, g)
}

func (h *Handler) handleDeleteDigest(w http.ResponseWriter, r *http.Request) {
	g, p, ok := h.digestFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	if err := h.meta.DeleteDigest(ctx, g.ID); err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "digest.deleted", g.DashboardID, map[string]any{"project": g.ProjectID, "digest": g.ID})
	w.WriteHeader(http.StatusNoContent)
}

// handleSendDigest sends a digest now (to try it), without moving its schedule.
func (h *Handler) handleSendDigest(w http.ResponseWriter, r *http.Request) {
	g, _, ok := h.digestFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if err := h.sendDigest(ctx, g); err != nil {
		writeJSON(w, map[string]any{"delivered": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"delivered": true})
}

// RunDigests sends due digests every minute until ctx ends.
func (h *Handler) RunDigests(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if !h.Tuning().DigestsEnabled {
			continue // switched off in the control panel; schedules resume when it's back on
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		due, err := h.meta.ClaimDueDigests(cctx, 10, 15*time.Minute)
		cancel()
		if err != nil {
			log.Printf("digests: %v", err)
			continue
		}
		for _, g := range due {
			sctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			runErr := ""
			if err := h.sendDigest(sctx, g); err != nil {
				runErr = err.Error()
				log.Printf("digest %s: %v", g.ID, err)
			}
			cancel()
			fctx, fcancel := context.WithTimeout(ctx, 10*time.Second)
			loc, _ := h.meta.ProjectZone(fctx, g.ProjectID)
			if err := h.meta.FinishDigest(fctx, g.ID, meta.NextDigestRun(time.Now(), g.Frequency, g.Hour, g.Weekday, loc), runErr); err != nil {
				log.Printf("digest %s: recording the run: %v", g.ID, err)
			}
			fcancel()
		}
	}
}

// DigestMessage is what a digest posts: Slack-ready text, and the numbers for anything else.
type DigestMessage struct {
	Text   string `json:"text"`
	Digest struct {
		Dashboard string       `json:"dashboard"`
		Project   string       `json:"project"`
		Cards     []DigestCard `json:"cards"`
		URL       string       `json:"url,omitempty"`
	} `json:"digest"`
}

type DigestCard struct {
	Title    string `json:"title"`
	Headline string `json:"headline"`
	Range    string `json:"range"`
}

const maxDigestCards = 12

func (h *Handler) sendDigest(ctx context.Context, g meta.Digest) error {
	if h.alerts == nil || h.alerts.Notifier == nil {
		return fmt.Errorf("digests are not enabled on this server")
	}
	d, err := h.meta.Dashboard(ctx, g.DashboardID)
	if err != nil {
		return err
	}
	p, err := h.meta.Project(ctx, d.ProjectID)
	if err != nil {
		return err
	}
	var items []dashItem
	if err := json.Unmarshal(d.Items, &items); err != nil {
		return err
	}
	q := h.NewQ(ctx, d.ProjectID)
	var m DigestMessage
	m.Digest.Dashboard, m.Digest.Project = d.Name, p.Name
	lines := []string{fmt.Sprintf("*%s* · %s", d.Name, p.Name)}
	reports := items[:0:0]
	for _, it := range items {
		if !it.isText() { // written notes have no headline number
			reports = append(reports, it)
		}
	}
	items = reports
	for i, it := range items {
		if i == maxDigestCards {
			lines = append(lines, fmt.Sprintf("…and %d more cards", len(items)-maxDigestCards))
			break
		}
		card := DigestCard{Title: it.Title}
		card.Headline, card.Range = h.digestHeadline(ctx, q, it)
		m.Digest.Cards = append(m.Digest.Cards, card)
		title := card.Title
		if title == "" {
			title = "Card " + fmt.Sprint(i+1)
		}
		lines = append(lines, fmt.Sprintf("• *%s*: %s _(%s)_", title, card.Headline, card.Range))
	}
	if h.alerts.AppURL != "" {
		m.Digest.URL = h.alerts.AppURL
		lines = append(lines, h.alerts.AppURL)
	}
	m.Text = strings.Join(lines, "\n")
	var errs []error
	if g.WebhookURL != "" {
		if err := h.alerts.Notifier.SendJSON(ctx, g.WebhookURL, m); err != nil {
			errs = append(errs, fmt.Errorf("webhook: %w", err))
		}
	}
	if len(g.Emails) > 0 {
		if err := h.emailDigest(ctx, g, m); err != nil {
			errs = append(errs, fmt.Errorf("email: %w", err))
		}
	}
	return errors.Join(errs...)
}

// emailDigest queues the digest for each recipient: the same headlines, as a plain list and a small table.
func (h *Handler) emailDigest(ctx context.Context, g meta.Digest, m DigestMessage) error {
	if !h.mailOn() {
		return errors.New("email isn't set up on this server (SMTP_HOST, SMTP_FROM)")
	}
	d := m.Digest
	var text, rows strings.Builder
	fmt.Fprintf(&text, "%s · %s\n\n", d.Dashboard, d.Project)
	for _, c := range d.Cards {
		fmt.Fprintf(&text, "- %s: %s (%s)\n", c.Title, c.Headline, c.Range)
		fmt.Fprintf(&rows, `<tr><td style="padding:6px 12px 6px 0;border-bottom:1px solid #e4e6ea">%s</td><td style="padding:6px 12px 6px 0;border-bottom:1px solid #e4e6ea"><b>%s</b></td><td style="padding:6px 0;border-bottom:1px solid #e4e6ea;color:#868a91">%s</td></tr>`,
			html.EscapeString(c.Title), html.EscapeString(c.Headline), html.EscapeString(c.Range))
	}
	if h.appURL != "" {
		fmt.Fprintf(&text, "\n%s\n", h.appURL)
	}
	text.WriteString("\nYou get this because you're a recipient of this dashboard's digest in infoOverload.")
	htm := fmt.Sprintf(`<div style="font-family:system-ui,-apple-system,Segoe UI,Roboto,sans-serif;font-size:15px;color:#16171a;max-width:620px"><h2 style="font-size:18px;margin:0 0 4px">%s</h2><p style="margin:0 0 14px;color:#50545b">%s</p><table style="border-collapse:collapse;font-size:14px;width:100%%">%s</table>`,
		html.EscapeString(d.Dashboard), html.EscapeString(d.Project), rows.String())
	if h.appURL != "" {
		htm += fmt.Sprintf(`<p style="margin-top:16px"><a href="%s" style="color:#2370cd">Open infoOverload</a></p>`, html.EscapeString(h.appURL))
	}
	htm += `<p style="color:#868a91;font-size:13px">You get this because you're a recipient of this dashboard's digest.</p></div>`
	subject := fmt.Sprintf("%s digest: %s", map[string]string{"daily": "Daily", "weekly": "Weekly"}[g.Frequency], d.Dashboard)
	for _, to := range g.Emails {
		if err := h.meta.EnqueueEmail(ctx, "digest", to, subject, text.String(), htm); err != nil {
			return err
		}
	}
	return nil
}

// digestHeadline runs a card and puts its main number in words (with the change against the previous period
// where the report has one). Errors become the headline, so one broken card doesn't stop the digest.
func (h *Handler) digestHeadline(ctx context.Context, q *query.Q, it dashItem) (string, string) {
	req, saved, err := reportRequest(it.Report)
	if err != nil {
		return "can't be summarised", ""
	}
	from, to, err := resolveRange(saved.Range, time.Now(), q.Loc)
	if err != nil {
		return "invalid time range", saved.Range
	}
	rng := rangeWords(saved.Range)
	switch req.Type {
	case "trends", "sessions", "active":
		req.Compare = true
	case "flows", "frequency":
		return "open the dashboard to see it", rng
	}
	req.Leaderboard = false
	res, err := h.runQuery(ctx, q, req, from, to)
	if err != nil {
		return "couldn't run: " + err.Error(), rng
	}
	switch v := res.(type) {
	case *query.TrendsResult:
		parts := []string{}
		for _, s := range v.Series {
			if s.Group != "" || len(parts) == 3 {
				continue
			}
			name := s.Name
			if name == "" {
				name = s.Label
			}
			parts = append(parts, fmt.Sprintf("%s %s%s", name, num(s.Total), change(s.Total, s.PrevTotal)))
		}
		if len(parts) == 0 && len(v.Series) > 0 {
			s := v.Series[0]
			parts = append(parts, fmt.Sprintf("top: %s %s", s.Name, num(s.Total)))
		}
		return strings.Join(parts, "; "), rng
	case *query.FunnelResult:
		if len(v.Steps) == 0 || v.Steps[0].Users == 0 {
			return "nobody started", rng
		}
		last := v.Steps[len(v.Steps)-1]
		return fmt.Sprintf("%.1f%% converted (%s → %s)", last.Rate*100, num(float64(v.Steps[0].Users)), num(float64(last.Users))), rng
	case *query.ActiveResult:
		var prev *float64
		if v.Previous != nil {
			prev = &v.Previous.AvgDAU
		}
		return fmt.Sprintf("%s active people, average DAU %s%s, MAU %s", num(float64(v.Summary.ActiveUsers)), num(v.Summary.AvgDAU), change(v.Summary.AvgDAU, prev), num(float64(v.Summary.MAU))), rng
	case *query.SessionsResult:
		var prev *float64
		if v.Previous != nil {
			x := float64(v.Previous.Sessions)
			prev = &x
		}
		return fmt.Sprintf("%s sessions%s, %.0f%% bounced", num(float64(v.Summary.Sessions)), change(float64(v.Summary.Sessions), prev), v.Summary.BounceRate*100), rng
	case *query.LifecycleResult:
		if v.QuickRatio == nil {
			return "no one went dormant", rng
		}
		return fmt.Sprintf("quick ratio %.2f (%s)", *v.QuickRatio, map[bool]string{true: "growing", false: "shrinking"}[*v.QuickRatio >= 1]), rng
	case []query.RetentionCohort:
		var size, back uint64
		for _, c := range v {
			if len(c.Retained) > 1 && c.Retained[1] != nil {
				size += c.Size
				back += *c.Retained[1]
			}
		}
		if size == 0 {
			return "not enough time has passed", rng
		}
		return fmt.Sprintf("%.1f%% came back the next period", float64(back)/float64(size)*100), rng
	case *query.ExperimentResult:
		if v.Winner != "" {
			return fmt.Sprintf("%s beats %s", v.Winner, v.Control), rng
		}
		return "no clear winner yet", rng
	}
	return "open the dashboard to see it", rng
}

func num(x float64) string {
	if math.Abs(x-math.Round(x)) < 1e-9 {
		s := fmt.Sprintf("%d", int64(math.Round(x)))
		// thousands separators
		neg := strings.HasPrefix(s, "-")
		s = strings.TrimPrefix(s, "-")
		for i := len(s) - 3; i > 0; i -= 3 {
			s = s[:i] + "," + s[i:]
		}
		if neg {
			s = "-" + s
		}
		return s
	}
	return fmt.Sprintf("%.2f", x)
}

func change(now float64, prev *float64) string {
	if prev == nil || *prev == 0 {
		return ""
	}
	d := (now/(*prev) - 1) * 100
	arrow := "▲"
	if d < 0 {
		arrow = "▼"
	}
	return fmt.Sprintf(" (%s %.0f%%)", arrow, math.Abs(d))
}

func rangeWords(r string) string {
	switch r {
	case "today":
		return "today"
	case "yesterday":
		return "yesterday"
	case "7d":
		return "last 7 days"
	case "30d":
		return "last 30 days"
	case "90d":
		return "last 3 months"
	case "180d":
		return "last 6 months"
	}
	if m := relativeRe.FindStringSubmatch(r); m != nil {
		return "last " + m[1] + " " + m[2] + "s"
	}
	return r
}
