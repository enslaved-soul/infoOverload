package api

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
)

var (
	logf      = log.Printf
	hashToken = auth.HashToken
)

// wrongCredentialsDelay slows down password guessing (nginx also limits sign-in attempts per IP).
const wrongCredentialsDelay = 400 * time.Millisecond

// secure reports whether cookies should carry the Secure flag: on HTTPS (directly or behind the gateway), or
// always when COOKIE_SECURE=1. Plain-HTTP local installs still work.
func (h *Handler) secure(r *http.Request) bool {
	switch h.cookieSecure {
	case "1", "true":
		return true
	case "0", "false":
		return false
	}
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (h *Handler) setCookie(w http.ResponseWriter, r *http.Request, name, value string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: int(ttl.Seconds()),
		HttpOnly: true, Secure: h.secure(r), SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) clearCookie(w http.ResponseWriter, r *http.Request, name string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: h.secure(r), SameSite: http.SameSiteLaxMode})
}

func clientIP(r *http.Request) string {
	if f := r.Header.Get("X-Forwarded-For"); f != "" {
		ip, _, _ := strings.Cut(f, ",")
		return strings.TrimSpace(ip)
	}
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return ip
}

// startSession signs a user in: a new session row and its cookie.
func (h *Handler) startSession(ctx context.Context, w http.ResponseWriter, r *http.Request, u meta.User) error {
	token, hash, err := auth.NewToken()
	if err != nil {
		return err
	}
	if err := h.meta.CreateSession(ctx, u.ID, hash, r.UserAgent(), clientIP(r)); err != nil {
		return err
	}
	h.setCookie(w, r, sessionCookie, token, meta.SessionTTL)
	h.clearCookie(w, r, demoCookie)
	return nil
}

func validEmail(e string) bool {
	if len(e) > 254 {
		return false
	}
	a, err := mail.ParseAddress(e)
	return err == nil && a.Address == e && strings.Contains(e, "@")
}

// ---- public ----

// handleAuthConfig tells the sign-in page what to show: the demo button, and the first-run setup form.
func (h *Handler) handleAuthConfig(w http.ResponseWriter, r *http.Request) {
	setup := false
	if h.meta != nil {
		ctx, cancel := h.adminCtx(r)
		defer cancel()
		n, err := h.meta.CountUsers(ctx)
		if err != nil {
			h.adminFail(w, err)
			return
		}
		setup = n == 0
	}
	writeJSON(w, map[string]any{"demo": h.demoProject != "", "setup_required": setup})
}

// handleSetup creates the first owner. It needs the setup code (ADMIN_PASSWORD from the server's settings), so
// only whoever runs the server can claim it, and works only while there are no users at all.
func (h *Handler) handleSetup(w http.ResponseWriter, r *http.Request) {
	var b struct {
		SetupCode string `json:"setup_code"`
		Email     string `json:"email"`
		Name      string `json:"name"`
		Password  string `json:"password"`
	}
	if !decode(w, r, &b) {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	// Answer "already done" before looking at the code, so after setup this endpoint can't be used to test
	// guesses of the setup code (which is also the owner's first password with ADMIN_EMAIL).
	if n, err := h.meta.CountUsers(ctx); err != nil {
		h.adminFail(w, err)
		return
	} else if n > 0 {
		http.Error(w, "setup is already done; sign in instead", http.StatusConflict)
		return
	}
	if !auth.SameSecret(b.SetupCode, h.setupSecret) {
		time.Sleep(wrongCredentialsDelay)
		http.Error(w, "wrong setup code: it is ADMIN_PASSWORD in the server's settings (.env)", http.StatusUnauthorized)
		return
	}
	email := meta.NormalizeEmail(b.Email)
	if !validEmail(email) {
		http.Error(w, "enter a valid email address", http.StatusBadRequest)
		return
	}
	if err := auth.CheckPasswordPolicy(b.Password); err != nil {
		http.Error(w, "password: "+err.Error(), http.StatusBadRequest)
		return
	}
	hash, err := auth.HashPassword(b.Password)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	u, err := h.meta.CreateFirstOwner(ctx, auth.NewID("u_"), email, b.Name, hash)
	if errors.Is(err, meta.ErrConflict) {
		http.Error(w, "setup is already done; sign in instead", http.StatusConflict)
		return
	}
	if err != nil {
		h.adminFail(w, err)
		return
	}
	if err := h.startSession(ctx, w, r, u); err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, &principal{user: &u}, "setup.owner_created", u.Email, nil)
	writeJSON(w, map[string]any{"user": u})
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decode(w, r, &b) {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	u, hash, err := h.meta.UserForLogin(ctx, b.Email)
	if err != nil && !errors.Is(err, meta.ErrNotFound) {
		h.adminFail(w, err)
		return
	}
	ok := false
	if err == nil {
		ok = auth.CheckPassword(hash, b.Password) && !u.Disabled
	} else {
		auth.DummyCheck(b.Password) // same timing whether or not the email exists
	}
	if !ok {
		time.Sleep(wrongCredentialsDelay)
		if err == nil {
			h.audit(ctx, &principal{user: &u}, "login.failed", u.Email, map[string]any{"ip": clientIP(r)})
		}
		http.Error(w, "wrong email or password", http.StatusUnauthorized)
		return
	}
	if err := h.startSession(ctx, w, r, u); err != nil {
		h.adminFail(w, err)
		return
	}
	full, err := h.meta.User(ctx, u.ID)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, &principal{user: &full}, "login", full.Email, map[string]any{"ip": clientIP(r)})
	writeJSON(w, map[string]any{"user": full})
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	if p := h.who(r); p != nil && p.session != "" {
		ctx, cancel := h.adminCtx(r)
		defer cancel()
		if err := h.meta.DeleteSession(ctx, p.session); err != nil {
			h.adminFail(w, err)
			return
		}
	}
	h.clearCookie(w, r, sessionCookie)
	h.clearCookie(w, r, demoCookie)
	w.WriteHeader(http.StatusNoContent)
}

// handleDemoLogin gives a visitor a short-lived read-only session for the demo project. No password: the demo is
// public by design. The token is signed, not stored.
func (h *Handler) handleDemoLogin(w http.ResponseWriter, r *http.Request) {
	if h.demoProject == "" {
		http.Error(w, "demo is not enabled", http.StatusNotFound)
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	if _, err := h.meta.Project(ctx, h.demoProject); err != nil {
		if errors.Is(err, meta.ErrNotFound) {
			http.Error(w, "demo project not found", http.StatusNotFound)
			return
		}
		h.adminFail(w, err)
		return
	}
	h.setCookie(w, r, demoCookie, h.signer.IssueViewer(h.demoProject, demoTTL), demoTTL)
	writeJSON(w, map[string]any{"demo_project": h.demoProject})
}

// handleInviteInfo shows what a link is for before the visitor fills in the form.
func (h *Handler) handleInviteInfo(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	inv, err := h.meta.InviteByToken(ctx, hashToken(r.PathValue("token")))
	if errors.Is(err, meta.ErrExpired) {
		http.Error(w, "this link has expired or was already used; ask for a new one", http.StatusGone)
		return
	}
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"kind": inv.Kind, "email": inv.Email, "role": inv.Role, "expires_at": inv.ExpiresAt})
}

// handleInviteAccept uses an invite (creates the account) or a reset link (sets a new password), then signs in.
func (h *Handler) handleInviteAccept(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if !decode(w, r, &b) {
		return
	}
	if err := auth.CheckPasswordPolicy(b.Password); err != nil {
		http.Error(w, "password: "+err.Error(), http.StatusBadRequest)
		return
	}
	hash, err := auth.HashPassword(b.Password)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	u, inv, err := h.meta.AcceptInvite(ctx, hashToken(r.PathValue("token")), b.Name, hash, auth.NewID("u_"))
	switch {
	case errors.Is(err, meta.ErrExpired):
		http.Error(w, "this link has expired or was already used; ask for a new one", http.StatusGone)
		return
	case errors.Is(err, meta.ErrConflict):
		http.Error(w, "there is already an account for this email; sign in instead", http.StatusConflict)
		return
	case err != nil:
		h.adminFail(w, err)
		return
	}
	if err := h.startSession(ctx, w, r, u); err != nil {
		h.adminFail(w, err)
		return
	}
	action := "invite.accepted"
	if inv.Kind == "reset" {
		action = "password.reset"
	}
	h.audit(ctx, &principal{user: &u}, action, u.Email, nil)
	writeJSON(w, map[string]any{"user": u})
}

// ---- signed in ----

// handleMe says who is signed in: a user (with their role and project access) or a demo visitor.
func (h *Handler) handleMe(w http.ResponseWriter, r *http.Request) {
	p := h.who(r)
	switch {
	case p == nil:
		http.Error(w, "sign in required", http.StatusUnauthorized)
	case p.user != nil:
		writeJSON(w, map[string]any{"user": p.user})
	case p.demo != "":
		writeJSON(w, map[string]any{"user": nil, "demo_project": p.demo})
	default:
		http.Error(w, "sign in required", http.StatusUnauthorized) // read keys are for the query API, not the dashboard
	}
}

func (h *Handler) handleLogoutAll(w http.ResponseWriter, r *http.Request, p *principal) {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	n, err := h.meta.DeleteUserSessions(ctx, p.user.ID, "")
	if err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "logout.everywhere", p.user.Email, map[string]any{"sessions": n})
	h.clearCookie(w, r, sessionCookie)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleChangePassword(w http.ResponseWriter, r *http.Request, p *principal) {
	var b struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if !decode(w, r, &b) {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	hash, err := h.meta.PasswordHash(ctx, p.user.ID)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	if !auth.CheckPassword(hash, b.Current) {
		time.Sleep(wrongCredentialsDelay)
		http.Error(w, "the current password is wrong", http.StatusBadRequest)
		return
	}
	if err := auth.CheckPasswordPolicy(b.New); err != nil {
		http.Error(w, "new password: "+err.Error(), http.StatusBadRequest)
		return
	}
	nh, err := auth.HashPassword(b.New)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	if err := h.meta.SetPassword(ctx, p.user.ID, nh, p.session); err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "password.changed", p.user.Email, nil)
	w.WriteHeader(http.StatusNoContent)
}
