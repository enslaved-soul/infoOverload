package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
)

// Chart annotations: anyone who can read the project sees them; editors add and remove them.

func (h *Handler) handleListAnnotations(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := h.can(w, r, id, meta.ProjectViewer); !ok {
		return
	}
	var from, to time.Time
	if v := r.URL.Query().Get("from"); v != "" {
		from, _ = time.Parse(time.RFC3339, v)
	}
	if v := r.URL.Query().Get("to"); v != "" {
		to, _ = time.Parse(time.RFC3339, v)
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	list, err := h.meta.Annotations(ctx, id, from, to)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"annotations": list})
}

func (h *Handler) handleCreateAnnotation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !h.usersOnly(w, r) {
		return
	}
	p, ok := h.can(w, r, id, meta.ProjectEditor)
	if !ok {
		return
	}
	var b struct {
		At   time.Time `json:"at"`
		Text string    `json:"text"`
	}
	if !decode(w, r, &b) {
		return
	}
	b.Text = strings.TrimSpace(b.Text)
	if b.Text == "" || len(b.Text) > 200 {
		http.Error(w, "a note needs text (at most 200 characters)", http.StatusBadRequest)
		return
	}
	if b.At.IsZero() || b.At.Year() < 2000 || b.At.After(time.Now().AddDate(1, 0, 0)) {
		http.Error(w, "a note needs a date", http.StatusBadRequest)
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	a, err := h.meta.CreateAnnotation(ctx, meta.Annotation{ID: auth.NewID("an_"), ProjectID: id, At: b.At, Text: b.Text, Author: p.email()}, p.userID())
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, a)
}

func (h *Handler) handleDeleteAnnotation(w http.ResponseWriter, r *http.Request) {
	if !h.usersOnly(w, r) {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	a, err := h.meta.Annotation(ctx, r.PathValue("aid"))
	if err != nil {
		h.adminFail(w, err)
		return
	}
	if _, ok := h.can(w, r, a.ProjectID, meta.ProjectEditor); !ok {
		return
	}
	if err := h.meta.DeleteAnnotation(ctx, a.ID); err != nil {
		h.adminFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
