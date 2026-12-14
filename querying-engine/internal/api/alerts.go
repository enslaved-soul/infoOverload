package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/alerts"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
)

// WithAlerts enables the alert endpoints (the runner also sends test messages).
func (h *Handler) WithAlerts(r *alerts.Runner) *Handler {
	h.alerts = r
	return h
}

// Alerts send data out of the server, to an address someone types in, so only project admins manage them.

type alertBody struct {
	Name       string            `json:"name"`
	Definition alerts.Definition `json:"definition"`
	Webhook    string            `json:"webhook_url"`
	// Emails: recipients with an account here (nil keeps the current ones on update).
	Emails []string `json:"emails"`
	// RemoveWebhook drops the webhook on update (emails only).
	RemoveWebhook bool  `json:"remove_webhook"`
	Enabled       *bool `json:"enabled"`
}

func (h *Handler) parseAlert(w http.ResponseWriter, r *http.Request, creating bool) (alertBody, json.RawMessage, bool) {
	var b alertBody
	if !decode(w, r, &b) {
		return b, nil, false
	}
	b.Name = strings.TrimSpace(b.Name)
	if b.Name == "" || len(b.Name) > 120 {
		http.Error(w, "name the alert (at most 120 characters)", http.StatusBadRequest)
		return b, nil, false
	}
	if err := b.Definition.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return b, nil, false
	}
	b.Webhook = strings.TrimSpace(b.Webhook)
	if b.Webhook != "" || (creating && len(b.Emails) == 0) {
		if err := h.alerts.Notifier.CheckURL(b.Webhook); err != nil {
			if b.Webhook == "" && h.mailOn() {
				err = errors.New("add a webhook URL or email recipients")
			}
			http.Error(w, err.Error(), http.StatusBadRequest)
			return b, nil, false
		}
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	emails, err := h.checkRecipients(ctx, b.Emails)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return b, nil, false
	}
	b.Emails = emails
	raw, _ := json.Marshal(b.Definition)
	return b, raw, true
}

func (h *Handler) alertsOn(w http.ResponseWriter) bool {
	if h.alerts == nil {
		http.Error(w, "alerts are not enabled on this server", http.StatusNotFound)
		return false
	}
	return true
}

func (h *Handler) handleListAlerts(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !h.alertsOn(w) {
		return
	}
	if _, ok := h.can(w, r, id, meta.ProjectAdmin); !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	as, err := h.meta.Alerts(ctx, id)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"alerts": as})
}

func (h *Handler) handleCreateAlert(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !h.alertsOn(w) || !h.usersOnly(w, r) {
		return
	}
	p, ok := h.can(w, r, id, meta.ProjectAdmin)
	if !ok {
		return
	}
	b, raw, ok := h.parseAlert(w, r, true)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	enabled := b.Enabled == nil || *b.Enabled
	a, err := h.meta.CreateAlert(ctx, meta.Alert{ID: auth.NewID("al_"), ProjectID: id, Name: b.Name, Definition: raw, WebhookURL: b.Webhook, Emails: b.Emails, Enabled: enabled}, p.userID())
	if err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "alert.created", a.Name, map[string]any{"project": id, "webhook": a.WebhookHint, "emails": a.Emails})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(a)
}

// alertFor loads an alert and checks the caller is an admin of its project.
func (h *Handler) alertFor(w http.ResponseWriter, r *http.Request) (meta.Alert, *principal, bool) {
	if !h.alertsOn(w) || !h.usersOnly(w, r) {
		return meta.Alert{}, nil, false
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	a, err := h.meta.Alert(ctx, r.PathValue("aid"))
	if err != nil {
		h.adminFail(w, err)
		return a, nil, false
	}
	p, ok := h.can(w, r, a.ProjectID, meta.ProjectAdmin)
	return a, p, ok
}

func (h *Handler) handleUpdateAlert(w http.ResponseWriter, r *http.Request) {
	a, p, ok := h.alertFor(w, r)
	if !ok {
		return
	}
	b, raw, ok := h.parseAlert(w, r, false)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	hasWebhook := (a.WebhookURL != "" && !b.RemoveWebhook) || b.Webhook != ""
	emails := a.Emails
	if b.Emails != nil {
		emails = b.Emails
	}
	if !hasWebhook && len(emails) == 0 {
		http.Error(w, "an alert needs a webhook or email recipients", http.StatusBadRequest)
		return
	}
	a.Name, a.Definition, a.WebhookURL, a.Emails, a.ClearWebhook = b.Name, raw, b.Webhook, b.Emails, b.RemoveWebhook && b.Webhook == ""
	if b.Enabled != nil {
		a.Enabled = *b.Enabled
	}
	a, err := h.meta.UpdateAlert(ctx, a)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "alert.updated", a.Name, map[string]any{"project": a.ProjectID, "webhook": a.WebhookHint, "enabled": a.Enabled})
	writeJSON(w, a)
}

func (h *Handler) handleDeleteAlert(w http.ResponseWriter, r *http.Request) {
	a, p, ok := h.alertFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	if err := h.meta.DeleteAlert(ctx, a.ID); err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "alert.deleted", a.Name, map[string]any{"project": a.ProjectID})
	w.WriteHeader(http.StatusNoContent)
}

// handleTestAlert measures the alert now and sends a test message, so the webhook can be checked.
func (h *Handler) handleTestAlert(w http.ResponseWriter, r *http.Request) {
	a, _, ok := h.alertFor(w, r)
	if !ok {
		return
	}
	def, err := alerts.Parse(a.Definition)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := h.analyticsCtx(r)
	defer cancel()
	c, err := alerts.Evaluate(ctx, h.NewQ(ctx, a.ProjectID), def, time.Now())
	if err != nil {
		h.fail(w, err)
		return
	}
	sendErr := h.alerts.Notify(ctx, a, def, "test", c)
	value := c.Value
	ev := meta.AlertEvent{State: "test", Value: &value, Baseline: c.Baseline, Delivered: sendErr == nil}
	if sendErr != nil {
		ev.Error = sendErr.Error()
	}
	_ = h.meta.AddAlertEvent(ctx, a.ID, ev)
	writeJSON(w, map[string]any{"value": c.Value, "baseline": c.Baseline, "breached": c.Breached, "delivered": sendErr == nil, "error": ev.Error})
}

func (h *Handler) handleAlertEvents(w http.ResponseWriter, r *http.Request) {
	a, _, ok := h.alertFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	evs, err := h.meta.AlertEvents(ctx, a.ID, 20)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"events": evs})
}
