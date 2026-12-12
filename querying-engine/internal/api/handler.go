package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/ClickHouse/clickhouse-go/v2/lib/proto"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/demo"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/query"
)

const (
	queryTimeout = 15 * time.Second
	tokenTTL     = 12 * time.Hour
	demoTTL      = 4 * time.Hour
)

var errRange = errors.New("from must be before to")

type Handler struct {
	conn driver.Conn
	meta *meta.Store
	// readKeys are static keys from QUERY_READ_KEYS; keys created in the dashboard live in ClickHouse.
	readKeys map[string]string
	admin    *auth.Admin
	// demoProject is the one project a read-only viewer token may see; empty disables the demo.
	demoProject string
	seeder      *demo.Seeder
}

func NewHandler(conn driver.Conn, store *meta.Store, readKeys map[string]string, admin *auth.Admin) *Handler {
	return &Handler{conn: conn, meta: store, readKeys: readKeys, admin: admin}
}

// WithSeeder enables the admin endpoints that build the built-in Demo project.
func (h *Handler) WithSeeder(s *demo.Seeder) *Handler {
	h.seeder = s
	return h
}

// WithDemoProject enables the public read-only demo for one project.
func (h *Handler) WithDemoProject(id string) *Handler {
	h.demoProject = id
	return h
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
	mux.HandleFunc("POST /v1/cohorts/preview", h.handleCohortPreview)
	mux.HandleFunc("GET /v1/meta/person-properties", h.handleMetaPersonProperties)
	mux.HandleFunc("POST /v1/people", h.handlePeople)
	mux.HandleFunc("GET /v1/people/{person}", h.handlePerson)
	mux.HandleFunc("GET /v1/people/{person}/events", h.handlePersonEvents)

	// Login: the admin password, or (when enabled) a one-click read-only demo session.
	mux.HandleFunc("GET /v1/auth/config", h.handleAuthConfig)
	mux.HandleFunc("POST /v1/auth/demo", h.handleDemoLogin)

	// Admin (dashboard): projects, keys, saved dashboards. A demo viewer may only read the demo project and its dashboards.
	mux.HandleFunc("POST /v1/admin/login", h.handleLogin)
	mux.HandleFunc("GET /v1/admin/projects", h.adminOrViewer(h.handleListProjects))
	mux.HandleFunc("POST /v1/admin/projects", h.adminOnly(h.handleCreateProject))
	mux.HandleFunc("GET /v1/admin/projects/{id}/keys", h.adminOnly(h.handleListKeys))
	mux.HandleFunc("POST /v1/admin/projects/{id}/keys", h.adminOnly(h.handleCreateKey))
	mux.HandleFunc("DELETE /v1/admin/keys/{key}", h.adminOnly(h.handleRevokeKey))
	mux.HandleFunc("GET /v1/admin/projects/{id}/dashboards", h.adminOrViewer(h.handleListDashboards))
	mux.HandleFunc("POST /v1/admin/projects/{id}/dashboards", h.adminOnly(h.handleCreateDashboard))
	mux.HandleFunc("PUT /v1/admin/dashboards/{id}", h.adminOnly(h.handleUpdateDashboard))
	mux.HandleFunc("DELETE /v1/admin/dashboards/{id}", h.adminOnly(h.handleDeleteDashboard))
	mux.HandleFunc("DELETE /v1/admin/projects/{id}", h.adminOnly(h.handleDeleteProject))
	mux.HandleFunc("GET /v1/admin/demo", h.adminOnly(h.handleDemoStatus))
	mux.HandleFunc("POST /v1/admin/demo", h.adminOnly(h.handleDemoCreate))
	mux.HandleFunc("GET /v1/admin/projects/{id}/cohorts", h.adminOrViewer(h.handleListCohorts))
	mux.HandleFunc("POST /v1/admin/projects/{id}/cohorts", h.adminOnly(h.handleCreateCohort))
	mux.HandleFunc("PUT /v1/admin/cohorts/{id}", h.adminOnly(h.handleUpdateCohort))
	mux.HandleFunc("DELETE /v1/admin/cohorts/{id}", h.adminOnly(h.handleDeleteCohort))
}

func (h *Handler) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

// ---- auth ----

func bearer(r *http.Request) (string, bool) {
	return strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
}

func (h *Handler) isAdmin(r *http.Request) bool {
	tok, ok := bearer(r)
	return ok && h.admin.Verify(tok)
}

// viewerProject returns the demo project when the request carries a valid read-only viewer token.
func (h *Handler) viewerProject(r *http.Request) (string, bool) {
	if h.demoProject == "" {
		return "", false
	}
	tok, ok := bearer(r)
	if !ok {
		return "", false
	}
	p, ok := h.admin.Viewer(tok)
	return p, ok && p == h.demoProject
}

// adminOrViewer lets the admin through, and a demo viewer only for read handlers that check the project themselves.
func (h *Handler) adminOrViewer(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.isAdmin(r) {
			p, ok := h.viewerProject(r)
			if !ok {
				http.Error(w, "login required", http.StatusUnauthorized)
				return
			}
			if id := r.PathValue("id"); id != "" && id != p {
				http.Error(w, "not available in the demo", http.StatusForbidden)
				return
			}
		}
		next(w, r)
	}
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
	// A demo viewer is pinned to the demo project, whatever X-Project-Id says.
	if p, ok := h.viewerProject(r); ok {
		return p, true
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
	writeJSON(w, map[string]any{"token": h.admin.Issue(tokenTTL), "expires_in": int(tokenTTL.Seconds()), "role": "admin"})
}

// handleAuthConfig tells the login page whether to offer the demo button.
func (h *Handler) handleAuthConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{"demo": h.demoProject != ""})
}

// handleDemoLogin issues a short-lived read-only token for the demo project. No password: the demo is public by design.
func (h *Handler) handleDemoLogin(w http.ResponseWriter, r *http.Request) {
	if h.demoProject == "" {
		http.Error(w, "demo is not enabled", http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	ps, err := h.meta.Projects(ctx)
	if err != nil {
		log.Printf("demo login: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	for _, p := range ps {
		if p.ID == h.demoProject {
			writeJSON(w, map[string]any{"token": h.admin.IssueViewer(h.demoProject, demoTTL), "expires_in": int(demoTTL.Seconds()), "role": "viewer"})
			return
		}
	}
	http.Error(w, "demo project not found", http.StatusNotFound)
}

// ---- unified query ----

// queryRequest is the body of POST /v1/query. Fields are shared between report types where the meaning is the
// same (filters, group_by, compare); each type reads what it needs.
type queryRequest struct {
	Type string `json:"type"` // trends | funnel | retention | active | flows
	From string `json:"from"`
	To   string `json:"to"`

	Filters     []query.Filter `json:"filters"`
	GroupBy     string         `json:"group_by"`
	Compare     bool           `json:"compare"`
	Granularity string         `json:"granularity"`

	// trends
	Series  []query.Metric `json:"series"`
	Formula string         `json:"formula"`
	Event   string         `json:"event"`   // legacy single-metric trends
	Measure string         `json:"measure"` // legacy single-metric trends

	// funnel
	Steps         []string `json:"steps"`
	WindowSeconds uint64   `json:"window_seconds"`
	Exclude       []string `json:"exclude"`

	// retention
	StartEvent  string `json:"start_event"`
	ReturnEvent string `json:"return_event"`
	Period      string `json:"period"`
	Periods     int    `json:"periods"`
	Mode        string `json:"mode"`

	// active
	Events []string `json:"events"`

	// flows (the anchor event is `event`)
	Direction string `json:"direction"`
	Depth     int    `json:"depth"`
	Collapse  bool   `json:"collapse"`
	Within    string `json:"within"`
	Top       int    `json:"top"`
}

// newQ binds a query to a project; cohort filters may only use that project's cohorts.
func (h *Handler) newQ(projectID string) *query.Q {
	return &query.Q{
		Conn:    h.conn,
		Project: projectID,
		Cohort: func(ctx context.Context, id string) (*query.CohortDef, error) {
			c, err := h.meta.Cohort(ctx, projectID, id)
			if err != nil {
				return nil, errors.Join(query.ErrInvalid, fmt.Errorf("unknown cohort %q", id))
			}
			var def query.CohortDef
			if err := json.Unmarshal(c.Definition, &def); err != nil {
				return nil, errors.Join(query.ErrInvalid, fmt.Errorf("cohort %q has an invalid definition", id))
			}
			return &def, nil
		},
	}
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
	q := h.newQ(projectID)

	var result any
	err = retryOnMemoryPressure(ctx, func() (err error) {
		result, err = h.runQuery(ctx, q, body, from, to)
		return err
	})
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"type": body.Type, "from": from, "to": to, "result": result})
}

func (h *Handler) runQuery(ctx context.Context, q *query.Q, body queryRequest, from, to time.Time) (result any, err error) {
	switch body.Type {
	case "trends":
		result, err = q.Trends(ctx, query.TrendsSpec{
			Series: body.Series, Formula: body.Formula, Filters: body.Filters, GroupBy: body.GroupBy,
			Granularity: body.Granularity, Compare: body.Compare, Event: body.Event, Measure: body.Measure,
		}, from, to)
	case "funnel":
		result, err = q.Funnel(ctx, query.FunnelSpec{Steps: body.Steps, WindowSeconds: body.WindowSeconds, Filters: body.Filters, GroupBy: body.GroupBy, Exclude: body.Exclude}, from, to)
	case "retention":
		result, err = q.Retention(ctx, query.RetentionSpec{
			StartEvent: body.StartEvent, ReturnEvent: body.ReturnEvent, Period: body.Period, Periods: body.Periods,
			Mode: body.Mode, Filters: body.Filters,
		}, from, to)
	case "active":
		result, err = q.Active(ctx, query.ActiveSpec{Events: body.Events, Filters: body.Filters, Compare: body.Compare}, from, to)
	case "flows":
		result, err = q.Flows(ctx, query.FlowsSpec{
			Event: body.Event, Direction: body.Direction, Depth: body.Depth, Collapse: body.Collapse, Within: body.Within, Top: body.Top, Filters: body.Filters,
		}, from, to)
	default:
		err = errors.Join(query.ErrInvalid, errors.New("type must be trends, funnel, retention, active or flows"))
	}
	return result, err
}

// retryOnMemoryPressure retries a read once when ClickHouse refused it for memory (code 241). On a small server
// that is usually a brief spike (merges, another heavy query) rather than the query itself being too big.
func retryOnMemoryPressure(ctx context.Context, run func() error) error {
	err := run()
	var ex *proto.Exception
	if err == nil || !errors.As(err, &ex) || ex.Code != 241 {
		return err
	}
	log.Printf("query hit ClickHouse memory limit, retrying once: %v", err)
	select {
	case <-time.After(400 * time.Millisecond):
	case <-ctx.Done():
		return err
	}
	return run()
}

// handleCohortPreview sizes a cohort: either an unsaved definition (the cohort builder) or a saved cohort by id.
func (h *Handler) handleCohortPreview(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectID(r)
	if !ok {
		http.Error(w, "invalid or missing credentials", http.StatusUnauthorized)
		return
	}
	var body struct {
		Definition *query.CohortDef `json:"definition"`
		CohortID   string           `json:"cohort_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	q := h.newQ(projectID)
	def := body.Definition
	if def == nil {
		if body.CohortID == "" {
			http.Error(w, "definition or cohort_id is required", http.StatusBadRequest)
			return
		}
		var err error
		if def, err = q.Cohort(ctx, body.CohortID); err != nil {
			h.fail(w, err)
			return
		}
	}
	var res *query.CohortPreview
	err := retryOnMemoryPressure(ctx, func() (err error) {
		res, err = q.PreviewCohort(ctx, *def)
		return err
	})
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, res)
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
	res, err := h.newQ(projectID).Trends(ctx, query.TrendsSpec{Event: eventName, Granularity: granularity}, from, to)
	if err != nil {
		h.fail(w, err)
		return
	}
	points := make([]query.TimeBucket, 0)
	if len(res.Series) > 0 {
		for _, p := range res.Series[0].Points {
			points = append(points, query.TimeBucket{Bucket: p.Bucket, Count: uint64(p.Value)})
		}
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
	res, err := h.newQ(projectID).Active(ctx, query.ActiveSpec{}, from, to)
	if err != nil {
		h.fail(w, err)
		return
	}
	type dauPoint struct {
		Day time.Time `json:"day"`
		DAU uint64    `json:"dau"`
	}
	points := make([]dauPoint, 0, len(res.Points))
	for _, p := range res.Points {
		points = append(points, dauPoint{Day: p.Day, DAU: p.DAU})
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
	res, err := h.newQ(projectID).Funnel(ctx, query.FunnelSpec{Steps: body.Steps, WindowSeconds: body.WindowSeconds}, from, to)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{
		"project_id": projectID, "window_seconds": body.WindowSeconds, "from": from, "to": to, "steps": res.Steps,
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
	events, err := h.newQ(projectID).Schema(ctx, from)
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
