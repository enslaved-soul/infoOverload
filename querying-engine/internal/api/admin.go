package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/demo"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/query"
)

func (h *Handler) adminCtx(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 10*time.Second)
}

func (h *Handler) adminFail(w http.ResponseWriter, err error) {
	if errors.Is(err, meta.ErrNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	log.Printf("admin request failed: %v", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return false
	}
	return true
}

func (h *Handler) handleListProjects(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	ps, err := h.meta.Projects(ctx)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	if !h.isAdmin(r) { // a demo viewer sees only the demo project
		only := ps[:0:0]
		for _, p := range ps {
			if p.ID == h.demoProject {
				only = append(only, p)
			}
		}
		ps = only
	}
	writeJSON(w, map[string]any{"projects": ps})
}

func (h *Handler) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > 100 {
		http.Error(w, "name is required (max 100 chars)", http.StatusBadRequest)
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	p, err := h.meta.CreateProject(ctx, name)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	// Every project starts with one write key and one read key.
	_, err = h.meta.CreateKey(ctx, p.ID, "write", "default")
	if err == nil {
		_, err = h.meta.CreateKey(ctx, p.ID, "read", "default")
	}
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, p)
}

func (h *Handler) handleListKeys(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	ks, err := h.meta.Keys(ctx, r.PathValue("id"))
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"keys": ks})
}

func (h *Handler) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Kind != "write" && body.Kind != "read" {
		http.Error(w, "kind must be write or read", http.StatusBadRequest)
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	k, err := h.meta.CreateKey(ctx, r.PathValue("id"), body.Kind, strings.TrimSpace(body.Name))
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, k)
}

func (h *Handler) handleRevokeKey(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	if err := h.meta.RevokeKey(ctx, r.PathValue("key")); err != nil {
		h.adminFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleListDashboards(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	ds, err := h.meta.Dashboards(ctx, r.PathValue("id"))
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"dashboards": ds})
}

func (h *Handler) handleCreateDashboard(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > 100 {
		http.Error(w, "name is required (max 100 chars)", http.StatusBadRequest)
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	d, err := h.meta.CreateDashboard(ctx, r.PathValue("id"), name)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, d)
}

func (h *Handler) handleUpdateDashboard(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name  string          `json:"name"`
		Items json.RawMessage `json:"items"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Items != nil && !json.Valid(body.Items) {
		http.Error(w, "items must be JSON", http.StatusBadRequest)
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	d, err := h.meta.UpdateDashboard(ctx, r.PathValue("id"), strings.TrimSpace(body.Name), body.Items)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, d)
}

func (h *Handler) handleDeleteDashboard(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	if err := h.meta.DeleteDashboard(ctx, r.PathValue("id")); err != nil {
		h.adminFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- cohorts ----

type cohortBody struct {
	Name       string           `json:"name"`
	Definition *query.CohortDef `json:"definition"`
}

func (b *cohortBody) parse(w http.ResponseWriter, r *http.Request, create bool) (json.RawMessage, bool) {
	if !decode(w, r, b) {
		return nil, false
	}
	b.Name = strings.TrimSpace(b.Name)
	if (create && b.Name == "") || len(b.Name) > 100 {
		http.Error(w, "name is required (max 100 chars)", http.StatusBadRequest)
		return nil, false
	}
	if b.Definition == nil {
		if create {
			http.Error(w, "definition is required", http.StatusBadRequest)
			return nil, false
		}
		return nil, true
	}
	if err := b.Definition.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return nil, false
	}
	raw, _ := json.Marshal(b.Definition)
	return raw, true
}

func (h *Handler) handleListCohorts(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	cs, err := h.meta.Cohorts(ctx, r.PathValue("id"))
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"cohorts": cs})
}

func (h *Handler) handleCreateCohort(w http.ResponseWriter, r *http.Request) {
	var b cohortBody
	def, ok := b.parse(w, r, true)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	c, err := h.meta.CreateCohort(ctx, r.PathValue("id"), b.Name, def)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, c)
}

func (h *Handler) handleUpdateCohort(w http.ResponseWriter, r *http.Request) {
	var b cohortBody
	def, ok := b.parse(w, r, false)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	c, err := h.meta.UpdateCohort(ctx, r.PathValue("id"), b.Name, def)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, c)
}

func (h *Handler) handleDeleteCohort(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	if err := h.meta.DeleteCohort(ctx, r.PathValue("id")); err != nil {
		h.adminFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- projects and the built-in demo ----

func (h *Handler) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	// Deleting events is a ClickHouse mutation and can take a while on big projects.
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if err := h.meta.DeleteProject(ctx, r.PathValue("id")); err != nil {
		h.adminFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleDemoStatus(w http.ResponseWriter, _ *http.Request) {
	if h.seeder == nil {
		http.Error(w, "demo seeding is not available", http.StatusNotFound)
		return
	}
	writeJSON(w, map[string]any{"project_id": demo.ProjectID, "status": h.seeder.Status()})
}

// handleDemoCreate (re)builds the Demo project in the background; poll GET /v1/admin/demo for progress.
func (h *Handler) handleDemoCreate(w http.ResponseWriter, r *http.Request) {
	if h.seeder == nil {
		http.Error(w, "demo seeding is not available", http.StatusNotFound)
		return
	}
	var body struct {
		Days int `json:"days"`
	}
	if r.ContentLength > 0 && !decode(w, r, &body) {
		return
	}
	if body.Days < 0 || body.Days > 365 {
		http.Error(w, "days must be between 1 and 365", http.StatusBadRequest)
		return
	}
	if !h.seeder.Start(body.Days) {
		http.Error(w, "the demo is already being built", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusAccepted)
	writeJSON(w, map[string]any{"project_id": demo.ProjectID, "status": h.seeder.Status()})
}
