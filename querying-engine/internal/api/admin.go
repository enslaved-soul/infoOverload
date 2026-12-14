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
	switch {
	case errors.Is(err, meta.ErrNotFound):
		http.Error(w, "not found", http.StatusNotFound)
	case errors.Is(err, meta.ErrConflict):
		http.Error(w, "already exists", http.StatusConflict)
	default:
		log.Printf("admin request failed: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return false
	}
	return true
}

func validName(w http.ResponseWriter, name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		http.Error(w, "name is required (max 100 chars)", http.StatusBadRequest)
		return "", false
	}
	return name, true
}

// ---- projects ----

// handleListProjects lists the projects the caller can see, each with the caller's role in it.
func (h *Handler) handleListProjects(w http.ResponseWriter, r *http.Request) {
	p := h.who(r)
	if p == nil || (p.user == nil && p.demo == "") {
		http.Error(w, "sign in required", http.StatusUnauthorized)
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	ps, err := h.meta.Projects(ctx)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	out := []meta.Project{}
	for _, pr := range ps {
		if role := p.projectRole(pr.ID); role != "" {
			pr.Role = role
			out = append(out, pr)
		}
	}
	writeJSON(w, map[string]any{"projects": out})
}

func (h *Handler) handleCreateProject(w http.ResponseWriter, r *http.Request, p *principal) {
	var body struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &body) {
		return
	}
	name, ok := validName(w, body.Name)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	pr, err := h.meta.CreateProject(ctx, name)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	// Every project starts with one write key and one read key.
	_, err = h.meta.CreateKey(ctx, pr.ID, "write", "default")
	if err == nil {
		_, err = h.meta.CreateKey(ctx, pr.ID, "read", "default")
	}
	if err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "project.created", pr.ID, map[string]any{"name": name})
	pr.Role = meta.ProjectAdmin
	writeJSON(w, pr)
}

// handleUpdateProject changes a project's name, time zone, ingestion rules (project admins) or automatic
// retention (which deletes data, so it also needs the permission to delete data).
func (h *Handler) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := h.can(w, r, id, meta.ProjectAdmin)
	if !ok {
		return
	}
	var b meta.ProjectSettings
	if !decode(w, r, &b) {
		return
	}
	detail := map[string]any{}
	if b.Name != nil {
		name, ok := validName(w, *b.Name)
		if !ok {
			return
		}
		b.Name, detail["name"] = &name, name
	}
	if b.Timezone != nil {
		if !meta.ValidTimezone(*b.Timezone) {
			http.Error(w, "unknown time zone; use an IANA name such as Asia/Kolkata or Europe/London", http.StatusBadRequest)
			return
		}
		detail["timezone"] = *b.Timezone
	}
	if b.RetentionDays != nil {
		if _, ok := h.deleter(w, r, id); !ok {
			return
		}
		if d := *b.RetentionDays; d != 0 && (d < 30 || d > 3650) {
			http.Error(w, "keep data for 30 to 3650 days, or 0 to keep everything", http.StatusBadRequest)
			return
		}
		detail["retention_days"] = *b.RetentionDays
	}
	if b.IngestPaused != nil {
		detail["ingest_paused"] = *b.IngestPaused
	}
	if b.BlockedEvents != nil {
		ev := []string{}
		seen := map[string]bool{}
		for _, e := range *b.BlockedEvents {
			e = strings.TrimSpace(e)
			if e == "" || seen[e] {
				continue
			}
			if len(e) > 256 {
				http.Error(w, "event names are at most 256 characters", http.StatusBadRequest)
				return
			}
			seen[e] = true
			ev = append(ev, e)
		}
		if len(ev) > 200 {
			http.Error(w, "block at most 200 event names", http.StatusBadRequest)
			return
		}
		b.BlockedEvents, detail["blocked_events"] = &ev, ev
	}
	if len(detail) == 0 {
		http.Error(w, "nothing to change", http.StatusBadRequest)
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	if err := h.meta.UpdateProject(ctx, id, b); err != nil {
		h.adminFail(w, err)
		return
	}
	if b.RetentionDays != nil && *b.RetentionDays > 0 {
		go h.meta.RetentionPass(context.Background()) // apply the new limit now rather than at the next pass
	}
	action := "project.updated"
	if len(detail) == 1 && b.Name != nil {
		action = "project.renamed"
	}
	h.audit(ctx, p, action, id, detail)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handleDeleteProject(w http.ResponseWriter, r *http.Request, p *principal) {
	// Deleting events is a ClickHouse mutation and can take a while on big projects.
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	id := r.PathValue("id")
	if err := h.meta.DeleteProject(ctx, id); err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "project.deleted", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// ---- keys (project admins) ----

func (h *Handler) handleListKeys(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := h.can(w, r, id, meta.ProjectAdmin); !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	ks, err := h.meta.Keys(ctx, id)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"keys": ks})
}

func (h *Handler) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := h.can(w, r, id, meta.ProjectAdmin)
	if !ok {
		return
	}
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
	k, err := h.meta.CreateKey(ctx, id, body.Kind, strings.TrimSpace(body.Name))
	if err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "key.created", id, map[string]any{"kind": k.Kind, "name": k.Name, "key": k.Key[:7] + "…"})
	writeJSON(w, k)
}

// usersOnly refuses changes from demo visitors and read keys (they are only ever viewers) before any lookup.
func (h *Handler) usersOnly(w http.ResponseWriter, r *http.Request) bool {
	p := h.who(r)
	if p == nil {
		http.Error(w, "sign in required", http.StatusUnauthorized)
		return false
	}
	if p.user == nil {
		http.Error(w, "read-only access can't change anything", http.StatusForbidden)
		return false
	}
	return true
}

func (h *Handler) handleRevokeKey(w http.ResponseWriter, r *http.Request) {
	if !h.usersOnly(w, r) {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	k, err := h.meta.Key(ctx, r.PathValue("key"))
	if err != nil {
		h.adminFail(w, err)
		return
	}
	p, ok := h.can(w, r, k.ProjectID, meta.ProjectAdmin)
	if !ok {
		return
	}
	if err := h.meta.RevokeKey(ctx, k.Key); err != nil {
		h.adminFail(w, err)
		return
	}
	h.audit(ctx, p, "key.revoked", k.ProjectID, map[string]any{"kind": k.Kind, "name": k.Name, "key": k.Key[:7] + "…"})
	w.WriteHeader(http.StatusNoContent)
}

// ---- dashboards (viewers read, editors change) ----

func (h *Handler) handleListDashboards(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := h.can(w, r, id, meta.ProjectViewer); !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	ds, err := h.meta.Dashboards(ctx, id)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"dashboards": ds})
}

func (h *Handler) handleCreateDashboard(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := h.can(w, r, id, meta.ProjectEditor); !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &body) {
		return
	}
	name, ok := validName(w, body.Name)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	d, err := h.meta.CreateDashboard(ctx, id, name)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, d)
}

// dashboardFor loads a dashboard by id and checks the caller's role in its project.
func (h *Handler) dashboardFor(w http.ResponseWriter, r *http.Request, min string) (meta.Dashboard, bool) {
	if !h.usersOnly(w, r) {
		return meta.Dashboard{}, false
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	d, err := h.meta.Dashboard(ctx, r.PathValue("id"))
	if err != nil {
		h.adminFail(w, err)
		return d, false
	}
	_, ok := h.can(w, r, d.ProjectID, min)
	return d, ok
}

func (h *Handler) handleUpdateDashboard(w http.ResponseWriter, r *http.Request) {
	d, ok := h.dashboardFor(w, r, meta.ProjectEditor)
	if !ok {
		return
	}
	var body struct {
		Name  string          `json:"name"`
		Items json.RawMessage `json:"items"`
	}
	if !decode(w, r, &body) {
		return
	}
	if body.Items != nil {
		var items []dashItem
		if err := json.Unmarshal(body.Items, &items); err != nil {
			http.Error(w, "items must be a list of cards", http.StatusBadRequest)
			return
		}
		for _, it := range items {
			if len(it.Text) > 20000 || len(it.Title) > 300 {
				http.Error(w, "a card's title or text is too long", http.StatusBadRequest)
				return
			}
		}
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	nd, err := h.meta.UpdateDashboard(ctx, d.ID, strings.TrimSpace(body.Name), body.Items)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, nd)
}

func (h *Handler) handleDeleteDashboard(w http.ResponseWriter, r *http.Request) {
	d, ok := h.dashboardFor(w, r, meta.ProjectEditor)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	if err := h.meta.DeleteDashboard(ctx, d.ID); err != nil {
		h.adminFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- cohorts (viewers read, editors change) ----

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
	id := r.PathValue("id")
	if _, ok := h.can(w, r, id, meta.ProjectViewer); !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	cs, err := h.meta.Cohorts(ctx, id)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"cohorts": cs})
}

func (h *Handler) handleCreateCohort(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := h.can(w, r, id, meta.ProjectEditor); !ok {
		return
	}
	var b cohortBody
	def, ok := b.parse(w, r, true)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	c, err := h.meta.CreateCohort(ctx, id, b.Name, def)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(c)
}

func (h *Handler) cohortFor(w http.ResponseWriter, r *http.Request) (meta.Cohort, bool) {
	if !h.usersOnly(w, r) {
		return meta.Cohort{}, false
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	c, err := h.meta.Cohort(ctx, "", r.PathValue("id"))
	if err != nil {
		h.adminFail(w, err)
		return c, false
	}
	_, ok := h.can(w, r, c.ProjectID, meta.ProjectEditor)
	return c, ok
}

func (h *Handler) handleUpdateCohort(w http.ResponseWriter, r *http.Request) {
	c, ok := h.cohortFor(w, r)
	if !ok {
		return
	}
	var b cohortBody
	def, ok := b.parse(w, r, false)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	nc, err := h.meta.UpdateCohort(ctx, c.ID, b.Name, def)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, nc)
}

func (h *Handler) handleDeleteCohort(w http.ResponseWriter, r *http.Request) {
	c, ok := h.cohortFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	if err := h.meta.DeleteCohort(ctx, c.ID); err != nil {
		h.adminFail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- the built-in demo (owners and admins) ----

func (h *Handler) handleDemoStatus(w http.ResponseWriter, _ *http.Request, _ *principal) {
	if h.seeder == nil {
		http.Error(w, "demo seeding is not available", http.StatusNotFound)
		return
	}
	writeJSON(w, map[string]any{"project_id": demo.ProjectID, "status": h.seeder.Status()})
}

// handleDemoCreate (re)builds the Demo project in the background; poll GET /v1/admin/demo for progress.
func (h *Handler) handleDemoCreate(w http.ResponseWriter, r *http.Request, p *principal) {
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
	h.audit(r.Context(), p, "demo.rebuilt", demo.ProjectID, map[string]any{"days": body.Days})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{"project_id": demo.ProjectID, "status": h.seeder.Status()})
}
