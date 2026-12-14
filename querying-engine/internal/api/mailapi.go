package api

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/mail"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
)

// Email: invites, password resets (by an admin, or "Forgot password?" on the sign-in page), alerts and digests.
// Messages go into the Postgres outbox; RunMail sends them in the background and retries failures.

// WithMail turns email on (SMTP_* settings). appURL is the dashboard's address, for links in messages.
func (h *Handler) WithMail(c mail.Config, appURL string) *Handler {
	h.mail, h.appURL = c, strings.TrimRight(appURL, "/")
	return h
}

func (h *Handler) mailOn() bool { return h.mail.Enabled() }

// RunMail sends queued messages until ctx ends. Every replica can run it: messages are claimed with SKIP LOCKED.
func (h *Handler) RunMail(ctx context.Context) {
	if !h.mailOn() {
		return
	}
	log.Printf("email: sending through %s:%d as %s", h.mail.Host, h.mail.Port, h.mail.From)
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		h.sendDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (h *Handler) sendDue(ctx context.Context) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	due, err := h.meta.ClaimEmails(cctx, 20)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			log.Printf("email: claiming: %v", err)
		}
		return
	}
	for _, e := range due {
		sctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		err := mail.Send(sctx, h.mail, mail.Message{To: e.To, Subject: e.Subject, Text: e.Text, HTML: e.HTML})
		cancel()
		if err != nil {
			log.Printf("email %d (%s): attempt %d failed: %v", e.ID, e.Kind, e.Attempts, err)
		}
		fctx, fcancel := context.WithTimeout(context.Background(), 5*time.Second)
		if ferr := h.meta.FinishEmail(fctx, e, err); ferr != nil {
			log.Printf("email %d: recording the outcome: %v", e.ID, ferr)
		}
		fcancel()
	}
}

// linkURL is the dashboard link for an invite or reset token.
func (h *Handler) linkURL(token string) string { return h.appURL + "/?link=" + token }

// emailInvite queues an invite (kind "invite") or password-reset (kind "reset") message with its link. It reports
// whether a message was queued.
func (h *Handler) emailInvite(ctx context.Context, kind, to, inviter, token string, expires time.Time) bool {
	if !h.mailOn() {
		return false
	}
	link := h.linkURL(token)
	var subject, text string
	switch kind {
	case "invite":
		who := "You've"
		if inviter != "" {
			who = inviter + " has"
		}
		subject = "You're invited to infoOverload"
		text = fmt.Sprintf("%s invited you to infoOverload, the product analytics your team uses.\n\nChoose a password to join:\n%s\n\nThe link works once, until %s.",
			who, link, expires.UTC().Format("2 January 2006 15:04 UTC"))
	default:
		subject = "Reset your infoOverload password"
		text = fmt.Sprintf("Someone asked to reset the password of your infoOverload account (%s).\n\nChoose a new password:\n%s\n\nThe link works once, until %s, and signs you out everywhere else. If you didn't ask for this, ignore this email: your password stays as it is.",
			to, link, expires.UTC().Format("2 January 2006 15:04 UTC"))
	}
	if err := h.meta.EnqueueEmail(ctx, kind, to, subject, text, simpleHTML(text, link)); err != nil {
		log.Printf("email: queueing %s for %s: %v", kind, to, err)
		return false
	}
	return true
}

// simpleHTML is a plain HTML version of a text email, with the link as a button.
func simpleHTML(text, link string) string {
	var b strings.Builder
	b.WriteString(`<div style="font-family:system-ui,-apple-system,Segoe UI,Roboto,sans-serif;font-size:15px;line-height:1.55;color:#16171a;max-width:560px">`)
	for _, para := range strings.Split(text, "\n\n") {
		if strings.TrimSpace(para) == link {
			fmt.Fprintf(&b, `<p><a href="%s" style="display:inline-block;background:#2370cd;color:#fff;text-decoration:none;padding:10px 18px;border-radius:8px;font-weight:600">Open infoOverload</a></p>`, html.EscapeString(link))
			continue
		}
		lines := strings.Split(para, "\n")
		for i, l := range lines {
			if l == link {
				lines[i] = fmt.Sprintf(`<a href="%s" style="display:inline-block;background:#2370cd;color:#fff;text-decoration:none;padding:10px 18px;border-radius:8px;font-weight:600;margin:6px 0">Open infoOverload</a>`, html.EscapeString(link))
			} else {
				lines[i] = html.EscapeString(l)
			}
		}
		fmt.Fprintf(&b, "<p>%s</p>", strings.Join(lines, "<br>"))
	}
	b.WriteString(`<p style="color:#868a91;font-size:13px">Sent by infoOverload.</p></div>`)
	return b.String()
}

// handleForgotPassword emails a reset link to an account's address. The answer is the same whether or not the
// address has an account, so it can't be used to find out who does; each account gets at most 3 links an hour.
func (h *Handler) handleForgotPassword(w http.ResponseWriter, r *http.Request) {
	if !h.mailOn() {
		http.Error(w, "email isn't set up on this server: ask an admin for a reset link", http.StatusNotFound)
		return
	}
	var b struct {
		Email string `json:"email"`
	}
	if !decode(w, r, &b) {
		return
	}
	email := meta.NormalizeEmail(b.Email)
	if !mail.ValidAddress(email) {
		http.Error(w, "enter your email address", http.StatusBadRequest)
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	start := time.Now()
	h.forgot(ctx, email)
	// Answer in the same time either way (an account lookup plus a write would otherwise be measurable).
	if d := 400*time.Millisecond - time.Since(start); d > 0 {
		time.Sleep(d)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) forgot(ctx context.Context, email string) {
	u, _, err := h.meta.UserForLogin(ctx, email)
	if err != nil || u.Disabled {
		return
	}
	if n, err := h.meta.RecentResets(ctx, u.ID, time.Now().Add(-time.Hour)); err != nil || n >= 3 {
		return
	}
	token, hash, err := auth.NewToken()
	if err != nil {
		return
	}
	inv := meta.Invite{ID: auth.NewID("i_"), Kind: "reset", Email: u.Email, Role: u.Role, Projects: []meta.Membership{}, UserID: u.ID,
		CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(meta.ResetTTL).UTC()}
	if err := h.meta.CreateInvite(ctx, inv, hash); err != nil {
		log.Printf("forgot password: %v", err)
		return
	}
	h.emailInvite(ctx, "reset", u.Email, "", token, inv.ExpiresAt)
	h.audit(ctx, &principal{user: &u}, "password.reset_requested", u.Email, nil)
}

// checkRecipients validates email recipients: at most 10 addresses, each an enabled account of this installation.
func (h *Handler) checkRecipients(ctx context.Context, addrs []string) ([]string, error) {
	if addrs == nil {
		return nil, nil
	}
	out := []string{}
	seen := map[string]bool{}
	for _, a := range addrs {
		a = meta.NormalizeEmail(a)
		if a == "" || seen[a] {
			continue
		}
		if !mail.ValidAddress(a) {
			return nil, fmt.Errorf("%q isn't an email address", a)
		}
		seen[a] = true
		out = append(out, a)
	}
	if len(out) > 10 {
		return nil, errors.New("at most 10 email recipients")
	}
	if len(out) == 0 {
		return out, nil
	}
	if !h.mailOn() {
		return nil, errors.New("email isn't set up on this server (SMTP_HOST, SMTP_FROM); use a webhook")
	}
	ok, err := h.meta.ActiveAccountEmails(ctx, out)
	if err != nil {
		return nil, err
	}
	for _, a := range out {
		if !ok[a] {
			return nil, fmt.Errorf("%s doesn't have an account here: emails go only to people on the Team page", a)
		}
	}
	return out, nil
}

// handleTestEmail sends a message to the signed-in owner or admin right away and reports what the server said.
func (h *Handler) handleTestEmail(w http.ResponseWriter, r *http.Request, p *principal) {
	if !h.mailOn() {
		writeJSON(w, map[string]any{"ok": false, "error": "email isn't set up: set SMTP_HOST, SMTP_FROM and the other SMTP_* settings"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	text := "This is a test from infoOverload's Control panel. Email works: invites, password resets, alerts and digests can be sent.\n\n" + h.appURL
	err := mail.Send(ctx, h.mail, mail.Message{To: p.email(), Subject: "infoOverload test email", Text: text, HTML: simpleHTML(text, h.appURL)})
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "to": p.email()})
}
