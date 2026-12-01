package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/query"
)

const (
	queryTimeout = 15 * time.Second
	tokenTTL     = 12 * time.Hour
)

var errRange = errors.New("from must be before to")

type Handler struct {
	conn driver.Conn
	meta *meta.Store
	// readKeys are static keys from QUERY_READ_KEYS; keys created in the dashboard live in ClickHouse.
	readKeys map[string]string
	admin    *auth.Admin
}

func NewHandler(conn driver.Conn, store *meta.Store, readKeys map[string]string, admin *auth.Admin) *Handler {
	return &Handler{conn: conn, meta: store, readKeys: readKeys, admin: admin}
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", h.handleHealth)

	// Analytics: authenticated with a read key, or an admin token plus X-Project-Id.
	mux.HandleFunc("POST /v1/query", h.handleQuery)
	mux.HandleFunc("GET /v1/events/count", h.handleCounts)
	mux.HandleFunc("GET /v1/users/dau", h.handleDAU)
	mux.HandleFunc("POST /v1/funnel", h.handleFunnel)
	mux.HandleFunc("GET /v1/meta/events", h.handleMetaEvents)
	mux.HandleFunc("GET /v1/meta/properties", h.handleMetaProperties)
	mux.HandleFunc("GET /v1/meta/values", h.handleMetaValues)
	mux.HandleFunc("GET /v1/meta/schema", h.handleMetaSchema)

	// Admin (dashboard): projects, keys, saved dashboards.
	mux.HandleFunc("POST /v1/admin/login", h.handleLogin)
	mux.HandleFunc("GET /v1/admin/projects", h.adminOnly(h.handleListProjects))
	mux.HandleFunc("POST /v1/admin/projects", h.adminOnly(h.handleCreateProject))
	mux.HandleFunc("GET /v1/admin/projects/{id}/keys", h.adminOnly(h.handleListKeys))
	mux.HandleFunc("POST /v1/admin/projects/{id}/keys", h.adminOnly(h.handleCreateKey))
	mux.HandleFunc("DELETE /v1/admin/keys/{key}", h.adminOnly(h.handleRevokeKey))
	mux.HandleFunc("GET /v1/admin/projects/{id}/dashboards", h.adminOnly(h.handleListDashboards))
	mux.HandleFunc("POST /v1/admin/projects/{id}/dashboards", h.adminOnly(h.handleCreateDashboard))
	mux.HandleFunc("PUT /v1/admin/dashboards/{id}", h.adminOnly(h.handleUpdateDashboard))
	mux.HandleFunc("DELETE /v1/admin/dashboards/{id}", h.adminOnly(h.handleDeleteDashboard))
}

func (h *Handler) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

// ---- auth ----

func (h *Handler) isAdmin(r *http.Request) bool {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && h.admin.Verify(tok)
}

func (h *Handler) adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.isAdmin(r) {
			http.Error(w, "admin login required", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

// projectID resolves the project for analytics calls.
func (h *Handler) projectID(r *http.Request) (string, bool) {
	if h.isAdmin(r) {
		id := r.Header.Get("X-Project-Id")
		return id, id != ""
	}
	key := r.Header.Get("X-Read-Key")
	if key == "" {
		key = r.URL.Query().Get("read_key")
	}
	if key == "" {
		return "", false
	}
	if p, ok := h.readKeys[key]; ok {
		return p, true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	return h.meta.LookupReadKey(ctx, key)
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if !h.admin.CheckPassword(body.Password) {
		time.Sleep(500 * time.Millisecond) // slow down guessing
		http.Error(w, "wrong password", http.StatusUnauthorized)
		return
	}
	writeJSON(w, map[string]any{"token": h.admin.Issue(tokenTTL), "expires_in": int(tokenTTL.Seconds())})
}

// ---- unified query ----

type queryRequest struct {
	Type string `json:"type"` // trends | funnel | retention
	From string `json:"from"`
	To   string `json:"to"`

	query.TrendsSpec
	query.RetentionSpec

	Steps         []string `json:"steps"`
	WindowSeconds uint64   `json:"window_seconds"`
}

func (h *Handler) handleQuery(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing credentials", http.StatusUnauthorized)
		return
	}
	var body queryRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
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

	var result any
	switch body.Type {
	case "trends":
		result, err = query.Trends(ctx, h.conn, projectID, body.TrendsSpec, from, to)
	case "funnel":
		if body.WindowSeconds == 0 {
			body.WindowSeconds = 7 * 24 * 3600
		}
		result, err = query.Funnel(ctx, h.conn, projectID, body.Steps, body.WindowSeconds, from, to)
	case "retention":
		result, err = query.Retention(ctx, h.conn, projectID, body.RetentionSpec, from, to)
	default:
		err = errors.Join(query.ErrInvalid, errors.New("type must be trends, funnel or retention"))
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"type": body.Type, "from": from, "to": to, "result": result})
}

func (h *Handler) fail(w http.ResponseWriter, err error) {
	if errors.Is(err, query.ErrInvalid) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	log.Printf("query failed: %v", err)
	http.Error(w, "query failed", http.StatusInternalServerError)
}

// ---- legacy single-purpose endpoints (read-key friendly) ----

func (h *Handler) handleCounts(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing credentials", http.StatusUnauthorized)
		return
	}
	from, to, err := parseRange(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	granularity := r.URL.Query().Get("granularity")
	if granularity == "" {
		granularity = "day"
	}
	eventName := r.URL.Query().Get("event_name")

	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	res, err := query.Trends(ctx, h.conn, projectID, query.TrendsSpec{Event: eventName, Granularity: granularity}, from, to)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{
		"project_id":  projectID,
		"event_name":  eventName,
		"granularity": granularity,
		"from":        from,
		"to":          to,
		"points":      res.Series[0].Points,
	})
}

func (h *Handler) handleDAU(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing credentials", http.StatusUnauthorized)
		return
	}
	from, to, err := parseRange(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	points, err := query.DAU(ctx, h.conn, projectID, from, to)
	if err != nil {
		h.fail(w, err)
		return
	}
	if points == nil {
		points = []query.DAUPoint{}
	}
	writeJSON(w, map[string]any{"project_id": projectID, "from": from, "to": to, "points": points})
}

type funnelRequest struct {
	Steps         []string `json:"steps"`
	WindowSeconds uint64   `json:"window_seconds"`
	From          string   `json:"from"`
	To            string   `json:"to"`
}

func (h *Handler) handleFunnel(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing credentials", http.StatusUnauthorized)
		return
	}
	var body funnelRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	if body.WindowSeconds == 0 {
		body.WindowSeconds = 7 * 24 * 3600
	}
	from, to, err := parseTimes(body.From, body.To)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	steps, err := query.Funnel(ctx, h.conn, projectID, body.Steps, body.WindowSeconds, from, to)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{
		"project_id": projectID, "window_seconds": body.WindowSeconds, "from": from, "to": to, "steps": steps,
	})
}

// ---- metadata for the query builder ----

func (h *Handler) handleMetaEvents(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing credentials", http.StatusUnauthorized)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	events, err := query.EventNames(ctx, h.conn, projectID)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"events": events})
}

func (h *Handler) handleMetaProperties(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing credentials", http.StatusUnauthorized)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	keys, err := query.PropertyKeys(ctx, h.conn, projectID, r.URL.Query().Get("event"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"properties": keys})
}

func (h *Handler) handleMetaValues(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing credentials", http.StatusUnauthorized)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	vals, err := query.PropertyValues(ctx, h.conn, projectID, r.URL.Query().Get("event"), r.URL.Query().Get("field"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"values": vals})
}

func (h *Handler) handleMetaSchema(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing credentials", http.StatusUnauthorized)
		return
	}
	days := 30
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 365 {
			http.Error(w, "days must be between 1 and 365", http.StatusBadRequest)
			return
		}
		days = n
	}
	from := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	events, err := query.Schema(ctx, h.conn, projectID, from)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"days": days, "events": events})
}

// ---- time parsing ----

func parseRange(r *http.Request) (time.Time, time.Time, error) {
	return parseTimes(r.URL.Query().Get("from"), r.URL.Query().Get("to"))
}

func parseTimes(fromStr, toStr string) (time.Time, time.Time, error) {
	now := time.Now().UTC()
	to := now
	from := now.Add(-7 * 24 * time.Hour)
	var err error
	if fromStr != "" {
		if from, err = parseTime(fromStr); err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	if toStr != "" {
		if to, err = parseTime(toStr); err != nil {
			return time.Time{}, time.Time{}, err
		}
		// Date-only "to" is treated as inclusive end of that day.
		if len(toStr) == len("2006-01-02") {
			to = to.Add(24 * time.Hour)
		}
	}
	if !from.Before(to) {
		return time.Time{}, time.Time{}, errRange
	}
	return from.UTC(), to.UTC(), nil
}

func parseTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02", s)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}
