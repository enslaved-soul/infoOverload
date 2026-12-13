package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
)

// Bulk deletion of a project's data: all of it, a time range, some events, or a range of some events.
// Owners may always; anyone else needs an owner's permission (can_delete_data) and must administer the project.

// deleter checks that the caller may delete data in the project.
func (h *Handler) deleter(w http.ResponseWriter, r *http.Request, projectID string) (*principal, bool) {
	if !h.usersOnly(w, r) {
		return nil, false
	}
	p, ok := h.can(w, r, projectID, meta.ProjectAdmin)
	if !ok {
		return nil, false
	}
	if !p.user.CanDeleteData {
		http.Error(w, "deleting data needs an owner's permission; an owner can allow it on the Team page", http.StatusForbidden)
		return nil, false
	}
	return p, true
}

type deletionRequest struct {
	meta.DataScope
	Confirm string `json:"confirm"` // the project's name, typed by the person
}

// scope validates a request's scope and adds the event names merged into the chosen ones.
func (h *Handler) scope(w http.ResponseWriter, r *http.Request, projectID string, sc meta.DataScope) (meta.DataScope, bool) {
	if err := sc.Validate(); err != nil {
		http.Error(w, strings.TrimPrefix(err.Error(), meta.ErrInvalid.Error()+": "), http.StatusBadRequest)
		return sc, false
	}
	if len(sc.Events) > 0 {
		ctx, cancel := h.adminCtx(r)
		defer cancel()
		merges, err := h.meta.Merges(ctx, projectID)
		if err != nil {
			h.adminFail(w, err)
			return sc, false
		}
		sc.Events = meta.ExpandMerged(sc.Events, merges)
	}
	return sc, true
}

// handlePreviewDeletion counts what a deletion would remove.
func (h *Handler) handlePreviewDeletion(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := h.deleter(w, r, id); !ok {
		return
	}
	var b deletionRequest
	if !decode(w, r, &b) {
		return
	}
	sc, ok := h.scope(w, r, id, b.DataScope)
	if !ok {
		return
	}
	ctx, cancel := contextWithTimeout(r, time.Minute)
	defer cancel()
	p, err := h.meta.PreviewDeletion(ctx, id, sc)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, p)
}

// handleCreateDeletion starts a deletion in the background and returns its record.
func (h *Handler) handleCreateDeletion(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := h.deleter(w, r, id)
	if !ok {
		return
	}
	var b deletionRequest
	if !decode(w, r, &b) {
		return
	}
	sc, ok := h.scope(w, r, id, b.DataScope)
	if !ok {
		return
	}
	ctx, cancel := contextWithTimeout(r, time.Minute)
	defer cancel()
	proj, err := h.meta.Project(ctx, id)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	if strings.TrimSpace(b.Confirm) != proj.Name {
		http.Error(w, "type the project's name to confirm", http.StatusBadRequest)
		return
	}
	pv, err := h.meta.PreviewDeletion(ctx, id, sc)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	d, err := h.meta.CreateDeletion(ctx, meta.DataDeletion{
		ID: auth.NewID("del_"), ProjectID: id, From: sc.From, To: sc.To, Events: sc.Events,
		Estimated: int64(pv.Events), Requester: p.email(),
	}, p.userID())
	if errors.Is(err, meta.ErrBusy) {
		http.Error(w, err.Error()+"; wait for it to finish", http.StatusConflict)
		return
	}
	if err != nil {
		h.adminFail(w, err)
		return
	}
	go h.meta.RunDeletion(d)
	h.audit(ctx, p, "data.deleted", id, map[string]any{
		"project": id, "from": sc.From, "to": sc.To, "events": sc.Events, "estimated": pv.Events, "deletion": d.ID,
	})
	writeJSON(w, d)
}

// handleListDeletions shows a project's deletions (project admins), so everyone who runs it can see what went.
func (h *Handler) handleListDeletions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !h.usersOnly(w, r) {
		return
	}
	if _, ok := h.can(w, r, id, meta.ProjectAdmin); !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	ds, err := h.meta.DataDeletions(ctx, id, 50)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"deletions": ds})
}
