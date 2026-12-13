package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/query"
)

// handleMetaEvents lists event names for the pickers: merged names folded into the name they were merged
// into, with descriptions and the hidden flag (the dashboard leaves hidden events out of pickers).
func (h *Handler) handleMetaEvents(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := h.analyticsCtx(r)
	defer cancel()
	events, err := query.EventNames(ctx, h.conn, projectID)
	if err != nil {
		h.fail(w, err)
		return
	}
	if h.meta != nil {
		defs, err := h.meta.Definitions(ctx, projectID)
		if err != nil {
			log.Printf("definitions for %s: %v", projectID, err)
		}
		merges := map[string]string{}
		byName := map[string]meta.Definition{}
		for _, d := range defs {
			if d.Kind != "event" {
				continue
			}
			byName[d.Name] = d
			if d.MergedInto != "" {
				merges[d.Name] = d.MergedInto
			}
		}
		events = query.FoldMerged(events, merges)
		for i := range events {
			if d, ok := byName[events[i].Name]; ok {
				events[i].Description, events[i].Hidden = d.Description, d.Hidden
			}
		}
	}
	writeJSON(w, map[string]any{"events": events})
}

// handleDefinitions lists every description, hidden flag and merge of a project.
func (h *Handler) handleDefinitions(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	defs, err := h.meta.Definitions(ctx, projectID)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	writeJSON(w, map[string]any{"definitions": defs})
}

// handleSetDefinition saves one definition (editors). Sending only kind and name clears it.
func (h *Handler) handleSetDefinition(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	p, ok := h.can(w, r, id, meta.ProjectEditor)
	if !ok {
		return
	}
	var d meta.Definition
	if !decode(w, r, &d) {
		return
	}
	ctx, cancel := h.adminCtx(r)
	defer cancel()
	if err := h.meta.SetDefinition(ctx, id, p.userID(), d); err != nil {
		if errors.Is(err, meta.ErrInvalid) {
			http.Error(w, strings.TrimPrefix(err.Error(), meta.ErrInvalid.Error()+": "), http.StatusBadRequest)
			return
		}
		h.adminFail(w, err)
		return
	}
	detail := map[string]any{"kind": d.Kind}
	if d.MergedInto != "" {
		detail["merged_into"] = d.MergedInto
	}
	h.audit(ctx, p, "definition.updated", d.Name, detail)
	w.WriteHeader(http.StatusNoContent)
}

// handleDeletePerson erases a person's data (project admins): their events, device links and properties.
func (h *Handler) handleDeletePerson(w http.ResponseWriter, r *http.Request) {
	id, person := r.PathValue("id"), r.PathValue("person")
	if !h.usersOnly(w, r) {
		return
	}
	p, ok := h.can(w, r, id, meta.ProjectAdmin)
	if !ok {
		return
	}
	if person == "" || len(person) > 256 {
		http.Error(w, "unknown person", http.StatusBadRequest)
		return
	}
	ctx, cancel := contextWithTimeout(r, 3*time.Minute)
	defer cancel()
	devices, err := h.meta.DeletePerson(ctx, id, person)
	if err != nil {
		h.adminFail(w, err)
		return
	}
	// The target is the person id the admin typed or clicked: the audit log is where the request is proven.
	h.audit(ctx, p, "person.deleted", person, map[string]any{"project": id, "devices": devices})
	writeJSON(w, map[string]any{"devices": devices})
}

func contextWithTimeout(r *http.Request, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), d)
}
