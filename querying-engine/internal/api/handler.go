package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/query"
)

const queryTimeout = 15 * time.Second

var errRange = errors.New("from must be before to")

type Handler struct {
	conn     driver.Conn
	readKeys map[string]string
}

func NewHandler(conn driver.Conn, readKeys map[string]string) *Handler {
	return &Handler{conn: conn, readKeys: readKeys}
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", h.handleHealth)
	mux.HandleFunc("GET /v1/events/count", h.handleCounts)
	mux.HandleFunc("GET /v1/users/dau", h.handleDAU)
	mux.HandleFunc("POST /v1/funnel", h.handleFunnel)
}

func (h *Handler) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

func (h *Handler) handleCounts(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing read key", http.StatusUnauthorized)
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
	points, err := query.Counts(ctx, h.conn, projectID, eventName, granularity, from, to)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if points == nil {
		points = []query.TimeBucket{}
	}
	writeJSON(w, map[string]any{
		"project_id":  projectID,
		"event_name":  eventName,
		"granularity": granularity,
		"from":        from,
		"to":          to,
		"points":      points,
	})
}

func (h *Handler) handleDAU(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing read key", http.StatusUnauthorized)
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
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if points == nil {
		points = []query.DAUPoint{}
	}
	writeJSON(w, map[string]any{
		"project_id": projectID,
		"from":       from,
		"to":         to,
		"points":     points,
	})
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
		http.Error(w, "invalid or missing read key", http.StatusUnauthorized)
		return
	}

	var body funnelRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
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
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{
		"project_id":     projectID,
		"window_seconds": body.WindowSeconds,
		"from":           from,
		"to":             to,
		"steps":          steps,
	})
}

func (h *Handler) projectID(r *http.Request) (string, bool) {
	key := r.Header.Get("X-Read-Key")
	if key == "" {
		key = r.URL.Query().Get("read_key")
	}
	if key == "" {
		return "", false
	}
	if h.readKeys == nil {
		return key, true
	}
	projectID, ok := h.readKeys[key]
	return projectID, ok
}

func parseRange(r *http.Request) (time.Time, time.Time, error) {
	return parseTimes(r.URL.Query().Get("from"), r.URL.Query().Get("to"))
}

func parseTimes(fromStr, toStr string) (time.Time, time.Time, error) {
	now := time.Now().UTC()
	to := now
	from := now.Add(-7 * 24 * time.Hour)
	var err error
	if fromStr != "" {
		from, err = parseTime(fromStr)
		if err != nil {
			return time.Time{}, time.Time{}, err
		}
	}
	if toStr != "" {
		to, err = parseTime(toStr)
		if err != nil {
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
