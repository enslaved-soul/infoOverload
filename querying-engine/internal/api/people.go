package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/query"
)

// handlePeople lists people active in a range (POST /v1/people), optionally filtered, searched or picked from a
// funnel step: {"from", "to", "search", "filters": [...], "funnel": {steps, window_seconds, step, mode, group}}.
func (h *Handler) handlePeople(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing credentials", http.StatusUnauthorized)
		return
	}
	var body struct {
		From string `json:"from"`
		To   string `json:"to"`
		query.PeopleSpec
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	from, to, err := parseTimes(body.From, body.To)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	var res *query.PeopleResult
	err = retryOnMemoryPressure(ctx, func() (err error) {
		res, err = h.newQ(projectID).People(ctx, body.PeopleSpec, from, to)
		return err
	})
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, res)
}

// handlePerson returns one person's profile (GET /v1/people/{person}).
func (h *Handler) handlePerson(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing credentials", http.StatusUnauthorized)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	p, err := h.newQ(projectID).Person(ctx, r.PathValue("person"))
	if err != nil {
		h.fail(w, err)
		return
	}
	if p == nil {
		http.Error(w, "no events for this person", http.StatusNotFound)
		return
	}
	writeJSON(w, p)
}

// handlePersonEvents pages through a person's events, newest first (GET /v1/people/{person}/events?before=&limit=).
func (h *Handler) handlePersonEvents(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing credentials", http.StatusUnauthorized)
		return
	}
	var before time.Time
	if v := r.URL.Query().Get("before"); v != "" {
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			http.Error(w, "before must be an RFC 3339 time", http.StatusBadRequest)
			return
		}
		before = t
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	evs, err := h.newQ(projectID).PersonEvents(ctx, r.PathValue("person"), before, limit)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"events": evs})
}

// handleMetaPersonProperties lists person-property keys with how many people have each (GET /v1/meta/person-properties).
func (h *Handler) handleMetaPersonProperties(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing credentials", http.StatusUnauthorized)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	props, err := query.PersonProperties(ctx, h.conn, projectID)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"properties": props})
}
