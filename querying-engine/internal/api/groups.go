package api

import (
	"encoding/json"
	"net/http"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/query"
)

// Groups (accounts, teams, workspaces…): which group types the project's events use, the groups of a type, and
// one group's profile. Read access, like the People page.

func (h *Handler) handleMetaGroups(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := h.analyticsCtx(r)
	defer cancel()
	types, err := query.GroupTypes(ctx, h.conn, projectID)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"types": types})
}

func (h *Handler) handleGroups(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectFor(w, r)
	if !ok {
		return
	}
	var body struct {
		query.GroupsSpec
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	from, to, err := parseTimes(body.From, body.To)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := h.analyticsCtx(r)
	defer cancel()
	res, err := h.NewQ(ctx, projectID).Groups(ctx, body.GroupsSpec, from, to)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, res)
}

func (h *Handler) handleGroupProfile(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := h.analyticsCtx(r)
	defer cancel()
	p, err := h.NewQ(ctx, projectID).GroupProfile(ctx, r.PathValue("type"), r.PathValue("key"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, p)
}
