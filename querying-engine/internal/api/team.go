package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
)

// Team management (owners and admins). Guard rails:
//   - only owners can create, change or remove owners, or reset an owner's password
//   - nobody can change their own role or disable or delete themselves (no accidental lock-out)
//   - there is always at least one active owner

func (h *Handler) handleListUsers(w http.ResponseWriter, r *http.Request, _ *principal) {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	us, err := h.meta.Users(ctx)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	inv, err := h.meta.PendingInvites(ctx)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"users": us, "invites": inv})
}

// validMemberships checks project roles and that the projects exist.
func (h *Handler) validMemberships(w http.ResponseWriter, r *http.Request, ms []meta.Membership) bool {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	for _, m := range ms {
		if !meta.ValidProjectRole(m.Role) {
			http.Error(w, "project role must be viewer, editor or admin", http.StatusBadRequest)
			return false
		}
		if _, err := h.meta.Project(ctx, m.ProjectID); err != nil {
			http.Error(w, "unknown project "+m.ProjectID, http.StatusBadRequest)
			return false
		}
	}
	return true
}

func (h *Handler) handleCreateInvite(w http.ResponseWriter, r *http.Request, p *principal) {
	var b struct {
		Email    string            `json:"email"`
		Role     string            `json:"role"`
		Projects []meta.Membership `json:"projects"`
	}
	if !decode(w, r, &b) {
		return
	}
	email := meta.NormalizeEmail(b.Email)
	if !validEmail(email) {
		http.Error(w, "enter a valid email address", http.StatusBadRequest)
		return
	}
	if b.Role == "" {
		b.Role = meta.RoleMember
	}
	if !meta.ValidInstanceRole(b.Role) {
		http.Error(w, "role must be owner, admin or member", http.StatusBadRequest)
		return
	}
	if b.Role == meta.RoleOwner && !p.owner() {
		http.Error(w, "only owners can invite owners", http.StatusForbidden)
		return
	}
	if b.Role != meta.RoleMember {
		b.Projects = nil // owners and admins see every project
	}
	if b.Projects == nil {
		b.Projects = []meta.Membership{}
	}
	if !h.validMemberships(w, r, b.Projects) {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	if _, _, err := h.meta.UserForLogin(ctx, email); err == nil {
		http.Error(w, "this person already has an account", http.StatusConflict)
		return
	}
	token, hash, err := auth.NewToken()
	if err != nil {
		h.adminFail(w, err)
		return
	}
	inv := meta.Invite{ID: auth.NewID("i_"), Kind: "invite", Email: email, Role: b.Role, Projects: b.Projects,
		CreatedBy: p.user.ID, CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(meta.InviteTTL).UTC()}
	if err := h.meta.CreateInvite(ctx, inv, hash); err != nil {
		h.adminFail(w, err)
		return
	}
	emailed := h.emailInvite(ctx, "invite", email, p.user.Name, token, inv.ExpiresAt)
	h.audit(ctx, p, "invite.created", email, map[string]any{"role": b.Role, "projects": b.Projects, "emailed": emailed})
	// The token is shown once, to whoever created it, to pass on (and emailed when email is set up); only its
	// hash is stored.
	writeJSON(w, map[string]any{"invite": inv, "token": token, "emailed": emailed})
}

func (h *Handler) handleDeleteInvite(w http.ResponseWriter, r *http.Request, p *principal) {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	if err := h.meta.DeleteInvite(ctx, r.PathValue("iid")); err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "invite.revoked", r.PathValue("iid"), nil)
	w.WriteHeader(http.StatusNoContent)
}

// target loads the user an admin action is about and applies the guard rails common to all of them.
func (h *Handler) target(w http.ResponseWriter, r *http.Request, p *principal, self string) (meta.User, bool) {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	u, err := h.meta.User(ctx, r.PathValue("uid"))
	if err != nil {
		h.adminFail(w, err)
		return u, false
	}
	if u.Role == meta.RoleOwner && !p.owner() {
		http.Error(w, "only owners can change owners", http.StatusForbidden)
		return u, false
	}
	if self != "" && u.ID == p.user.ID {
		http.Error(w, "you can't "+self+" yourself", http.StatusBadRequest)
		return u, false
	}
	return u, true
}

// keepsAnOwner refuses a change that would leave no active owner.
func (h *Handler) keepsAnOwner(w http.ResponseWriter, r *http.Request, u meta.User) bool {
	if u.Role != meta.RoleOwner || u.Disabled {
		return true
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	n, err := h.meta.CountActiveOwners(ctx)
	if err != nil {
		h.adminFail(w, err)
		return false
	}
	if n <= 1 {
		http.Error(w, "there must always be at least one owner; make someone else an owner first", http.StatusBadRequest)
		return false
	}
	return true
}

func (h *Handler) handleUpdateUser(w http.ResponseWriter, r *http.Request, p *principal) {
	var b struct {
		Role     *string `json:"role"`
		Name     *string `json:"name"`
		Disabled *bool   `json:"disabled"`
		// Only owners grant or take away the right to delete data in bulk.
		CanDeleteData *bool `json:"can_delete_data"`
		// Owners and admins (everyone who reaches this endpoint) choose who else may manage AI connections.
		CanManageAI *bool `json:"can_manage_ai"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.CanDeleteData != nil && !p.owner() {
		http.Error(w, "only owners can choose who may delete data", http.StatusForbidden)
		return
	}
	self := ""
	if b.Role != nil || b.Disabled != nil {
		self = "change the role of or disable"
	}
	u, ok := h.target(w, r, p, self)
	if !ok {
		return
	}
	if b.Role != nil {
		if !meta.ValidInstanceRole(*b.Role) {
			http.Error(w, "role must be owner, admin or member", http.StatusBadRequest)
			return
		}
		if *b.Role == meta.RoleOwner && !p.owner() {
			http.Error(w, "only owners can make someone an owner", http.StatusForbidden)
			return
		}
	}
	losesOwner := (b.Role != nil && *b.Role != meta.RoleOwner) || (b.Disabled != nil && *b.Disabled)
	if losesOwner && !h.keepsAnOwner(w, r, u) {
		return
	}
	if b.Name != nil {
		n := strings.TrimSpace(*b.Name)
		if len(n) > 100 {
			http.Error(w, "name is too long", http.StatusBadRequest)
			return
		}
		b.Name = &n
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	if err := h.meta.UpdateUser(ctx, u.ID, meta.UserPatch{Role: b.Role, Name: b.Name, Disabled: b.Disabled, CanDeleteData: b.CanDeleteData, CanManageAI: b.CanManageAI}); err != nil {
		h.adminFail(w, err)
		return
	}
	detail := map[string]any{}
	if b.Role != nil {
		detail["role"] = map[string]string{"from": u.Role, "to": *b.Role}
	}
	if b.Disabled != nil {
		detail["disabled"] = *b.Disabled
	}
	if b.CanDeleteData != nil {
		detail["can_delete_data"] = *b.CanDeleteData
	}
	if b.CanManageAI != nil {
		detail["can_manage_ai"] = *b.CanManageAI
	}
	h.audit(ctx, p, "user.updated", u.Email, detail)
	nu, err := h.meta.User(ctx, u.ID)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, nu)
}

func (h *Handler) handleDeleteUser(w http.ResponseWriter, r *http.Request, p *principal) {
	u, ok := h.target(w, r, p, "delete")
	if !ok || !h.keepsAnOwner(w, r, u) {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	if err := h.meta.DeleteUser(ctx, u.ID); err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "user.deleted", u.Email, nil)
	w.WriteHeader(http.StatusNoContent)
}

// handleSetMembership gives a member a role in a project, or removes them from it (role "").
func (h *Handler) handleSetMembership(w http.ResponseWriter, r *http.Request, p *principal) {
	var b struct {
		Role string `json:"role"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.Role != "" && !meta.ValidProjectRole(b.Role) {
		http.Error(w, "role must be viewer, editor or admin (or empty to remove)", http.StatusBadRequest)
		return
	}
	u, ok := h.target(w, r, p, "")
	if !ok {
		return
	}
	if u.Role != meta.RoleMember {
		http.Error(w, "owners and admins already have access to every project", http.StatusBadRequest)
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	pid := r.PathValue("pid")
	if _, err := h.meta.Project(ctx, pid); err != nil {
		h.adminFail(w, err)
		return
	}
	if err := h.meta.SetMembership(ctx, u.ID, pid, b.Role); err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "member.updated", u.Email, map[string]any{"project": pid, "role": b.Role})
	w.WriteHeader(http.StatusNoContent)
}

// handleResetLink creates a one-time link for a user to set a new password (there is no email sending: the admin
// passes the link on).
func (h *Handler) handleResetLink(w http.ResponseWriter, r *http.Request, p *principal) {
	u, ok := h.target(w, r, p, "")
	if !ok {
		return
	}
	if u.Disabled {
		http.Error(w, "enable the account first", http.StatusBadRequest)
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	token, hash, err := auth.NewToken()
	if err != nil {
		h.adminFail(w, err)
		return
	}
	inv := meta.Invite{ID: auth.NewID("i_"), Kind: "reset", Email: u.Email, Role: u.Role, Projects: []meta.Membership{}, UserID: u.ID,
		CreatedBy: p.user.ID, CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().Add(meta.ResetTTL).UTC()}
	if err := h.meta.CreateInvite(ctx, inv, hash); err != nil {
		h.adminFail(w, err)
		return
	}
	emailed := h.emailInvite(ctx, "reset", u.Email, "", token, inv.ExpiresAt)
	h.audit(ctx, p, "password.reset_link", u.Email, map[string]any{"emailed": emailed})
	writeJSON(w, map[string]any{"token": token, "expires_at": inv.ExpiresAt, "emailed": emailed})
}

func (h *Handler) handleAudit(w http.ResponseWriter, r *http.Request, _ *principal) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	es, err := h.meta.AuditLog(ctx, limit)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"entries": es})
}
