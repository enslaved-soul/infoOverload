package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/ClickHouse/clickhouse-go/v2/lib/proto"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/alerts"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/demo"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/mail"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/query"
)

const (
	queryTimeout = 15 * time.Second
	demoTTL      = 4 * time.Hour
)

var errRange = errors.New("from must be before to")

// maxRange is the longest span a report may cover (the dashboard's custom ranges go up to 730 days).
const maxRange = 731 * 24 * time.Hour

var errRangeTooLong = errors.New("the time range can be at most 2 years")

// DefaultQueryMemory is ClickHouse's per-query memory cap for reports, unless QUERY_MAX_MEMORY says otherwise.
const DefaultQueryMemory = 1 << 30

// analyticsCtx bounds one report request: the query timeout, plus ClickHouse settings so a single (possibly
// anonymous, via the public demo) report can't take the server's memory or write anything. Big GROUP BYs
// and sorts spill to disk at half the cap instead of failing.
func (h *Handler) analyticsCtx(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(h.ReportContext(r.Context()), time.Duration(h.Tuning().QueryTimeoutSeconds)*time.Second)
}

// ReportContext carries the ClickHouse limits every report runs with (read-only, memory cap), for report
// queries that don't come from a request (alerts).
func (h *Handler) ReportContext(ctx context.Context) context.Context {
	return clickhouse.Context(ctx, clickhouse.WithSettings(reportSettings(int64(h.Tuning().QueryMemoryMB)<<20)))
}

func reportSettings(mem int64) clickhouse.Settings {
	if mem <= 0 {
		mem = DefaultQueryMemory
	}
	return clickhouse.Settings{
		"readonly":                           2,
		"max_memory_usage":                   mem,
		"max_bytes_before_external_group_by": mem / 2,
		"max_bytes_before_external_sort":     mem / 2,
		"max_result_rows":                    500_000,
		"result_overflow_mode":               "throw",
	}
}

type Handler struct {
	conn        driver.Conn
	queryMemory int64 // per-report ClickHouse memory cap in bytes (DefaultQueryMemory when 0)
	alerts      *alerts.Runner
	meta        *meta.Store
	// readKeys are static keys from QUERY_READ_KEYS; keys created in the dashboard live in Postgres.
	readKeys map[string]string
	// signer issues the demo's read-only tokens; setupSecret (ADMIN_PASSWORD) unlocks first-run setup.
	signer      *auth.Signer
	setupSecret string
	// cookieSecure: "" = Secure on HTTPS only (auto), "1" = always, "0" = never.
	cookieSecure string
	// demoProject is the one project a demo visitor may see; empty disables the demo.
	demoProject string
	seeder      *demo.Seeder
	tuning      tuningCache // control panel settings, cached
	results     resultCache // report results, for a minute (resultcache.go)
	// Asking questions (ask.go): aiPrivate allows AI endpoints on private networks; aiClient makes the calls.
	aiPrivate bool
	aiClient  *http.Client
	// Email (mailapi.go): the SMTP server, and the dashboard's address for links.
	mail   mail.Config
	appURL string
}

func NewHandler(conn driver.Conn, store *meta.Store, readKeys map[string]string, signer *auth.Signer, setupSecret string) *Handler {
	return &Handler{conn: conn, meta: store, readKeys: readKeys, signer: signer, setupSecret: setupSecret}
}

// WithCookieSecure overrides when cookies get the Secure flag (COOKIE_SECURE).
func (h *Handler) WithCookieSecure(v string) *Handler {
	h.cookieSecure = v
	return h
}

// WithQueryMemory sets the per-report ClickHouse memory cap (QUERY_MAX_MEMORY, bytes).
func (h *Handler) WithQueryMemory(bytes int64) *Handler {
	h.queryMemory = bytes
	return h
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

// Register adds every route. Each one states who may call it: analytics and people need read access to the
// project (a signed-in member, the demo visitor for the demo project, or a read key); saving dashboards and
// cohorts needs editor; keys and project settings need project admin; team, project creation and deletion, and
// the demo builder need an instance owner or admin. Use Routes() for the CSRF-protected handler.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", h.handleHealth)

	// Analytics (read access to the project).
	mux.HandleFunc("POST /v1/query", h.handleQuery)
	mux.HandleFunc("GET /v1/events/count", h.handleCounts)
	mux.HandleFunc("GET /v1/users/dau", h.handleDAU)
	mux.HandleFunc("POST /v1/funnel", h.handleFunnel)
	mux.HandleFunc("GET /v1/ai", h.signedIn(h.handleAIStatus))
	mux.HandleFunc("POST /v1/ai/ask", h.handleAsk)
	mux.HandleFunc("GET /v1/admin/ai/connections", h.aiManager(h.handleAIConnections))
	mux.HandleFunc("POST /v1/admin/ai/connections", h.aiManager(h.handleCreateAIConnection))
	mux.HandleFunc("PATCH /v1/admin/ai/connections/{id}", h.aiManager(h.handleUpdateAIConnection))
	mux.HandleFunc("DELETE /v1/admin/ai/connections/{id}", h.aiManager(h.handleDeleteAIConnection))
	mux.HandleFunc("POST /v1/admin/ai/connections/{id}/test", h.aiManager(h.handleTestAIConnection))
	mux.HandleFunc("GET /v1/meta/events", h.handleMetaEvents)
	mux.HandleFunc("GET /v1/meta/properties", h.handleMetaProperties)
	mux.HandleFunc("GET /v1/meta/values", h.handleMetaValues)
	mux.HandleFunc("GET /v1/meta/schema", h.handleMetaSchema)
	mux.HandleFunc("GET /v1/meta/person-properties", h.handleMetaPersonProperties)
	mux.HandleFunc("GET /v1/meta/groups", h.handleMetaGroups)
	mux.HandleFunc("POST /v1/groups", h.handleGroups)
	mux.HandleFunc("GET /v1/groups/{type}/{key}", h.handleGroupProfile)
	mux.HandleFunc("GET /v1/meta/definitions", h.handleDefinitions)
	mux.HandleFunc("POST /v1/cohorts/preview", h.handleCohortPreview)
	mux.HandleFunc("POST /v1/people", h.handlePeople)
	mux.HandleFunc("GET /v1/people/{person}", h.handlePerson)
	mux.HandleFunc("GET /v1/people/{person}/events", h.handlePersonEvents)

	// Signing in.
	mux.HandleFunc("GET /v1/auth/config", h.handleAuthConfig)
	mux.HandleFunc("POST /v1/auth/setup", h.handleSetup)
	mux.HandleFunc("POST /v1/auth/login", h.handleLogin)
	mux.HandleFunc("POST /v1/auth/forgot", h.handleForgotPassword)
	mux.HandleFunc("POST /v1/auth/logout", h.handleLogout)
	mux.HandleFunc("POST /v1/auth/demo", h.handleDemoLogin)
	mux.HandleFunc("GET /v1/auth/me", h.handleMe)
	mux.HandleFunc("POST /v1/auth/logout-all", h.signedIn(h.handleLogoutAll))
	mux.HandleFunc("POST /v1/auth/password", h.signedIn(h.handleChangePassword))
	mux.HandleFunc("GET /v1/auth/links/{token}", h.handleInviteInfo)
	mux.HandleFunc("POST /v1/auth/links/{token}", h.handleInviteAccept)

	// Projects and what belongs to them.
	mux.HandleFunc("GET /v1/admin/projects", h.handleListProjects)
	mux.HandleFunc("POST /v1/admin/projects", h.instanceAdmin(h.handleCreateProject))
	mux.HandleFunc("PATCH /v1/admin/projects/{id}", h.handleUpdateProject)
	mux.HandleFunc("DELETE /v1/admin/projects/{id}", h.instanceAdmin(h.handleDeleteProject))
	mux.HandleFunc("GET /v1/admin/projects/{id}/keys", h.handleListKeys)
	mux.HandleFunc("POST /v1/admin/projects/{id}/keys", h.handleCreateKey)
	mux.HandleFunc("DELETE /v1/admin/keys/{key}", h.handleRevokeKey)
	mux.HandleFunc("GET /v1/admin/projects/{id}/dashboards", h.handleListDashboards)
	mux.HandleFunc("POST /v1/admin/projects/{id}/dashboards", h.handleCreateDashboard)
	mux.HandleFunc("PUT /v1/admin/dashboards/{id}", h.handleUpdateDashboard)
	mux.HandleFunc("DELETE /v1/admin/dashboards/{id}", h.handleDeleteDashboard)
	mux.HandleFunc("GET /v1/admin/projects/{id}/cohorts", h.handleListCohorts)
	mux.HandleFunc("POST /v1/admin/projects/{id}/cohorts", h.handleCreateCohort)
	mux.HandleFunc("PUT /v1/admin/cohorts/{id}", h.handleUpdateCohort)
	mux.HandleFunc("DELETE /v1/admin/cohorts/{id}", h.handleDeleteCohort)
	mux.HandleFunc("PUT /v1/admin/projects/{id}/definitions", h.handleSetDefinition)
	mux.HandleFunc("DELETE /v1/admin/projects/{id}/people/{person}", h.handleDeletePerson)
	mux.HandleFunc("GET /v1/admin/dashboards/{id}/shares", h.handleListShares)
	mux.HandleFunc("POST /v1/admin/dashboards/{id}/shares", h.handleCreateShare)
	mux.HandleFunc("DELETE /v1/admin/shares/{sid}", h.handleDeleteShare)
	mux.HandleFunc("GET /v1/admin/dashboards/{id}/digests", h.handleListDigests)
	mux.HandleFunc("POST /v1/admin/dashboards/{id}/digests", h.handleCreateDigest)
	mux.HandleFunc("PUT /v1/admin/digests/{gid}", h.handleUpdateDigest)
	mux.HandleFunc("DELETE /v1/admin/digests/{gid}", h.handleDeleteDigest)
	mux.HandleFunc("POST /v1/admin/digests/{gid}/send", h.handleSendDigest)
	// Shared dashboards: no sign-in; the token in the path is the access.
	mux.HandleFunc("GET /v1/shared/{token}", h.handleSharedDashboard)
	mux.HandleFunc("POST /v1/shared/{token}/items/{item}", h.handleSharedQuery)
	mux.HandleFunc("POST /v1/admin/projects/{id}/import", h.handleImport)
	mux.HandleFunc("GET /v1/admin/projects/{id}/annotations", h.handleListAnnotations)
	mux.HandleFunc("POST /v1/admin/projects/{id}/annotations", h.handleCreateAnnotation)
	mux.HandleFunc("DELETE /v1/admin/annotations/{aid}", h.handleDeleteAnnotation)
	mux.HandleFunc("GET /v1/admin/projects/{id}/deletions", h.handleListDeletions)
	mux.HandleFunc("POST /v1/admin/projects/{id}/deletions/preview", h.handlePreviewDeletion)
	mux.HandleFunc("POST /v1/admin/projects/{id}/deletions", h.handleCreateDeletion)
	mux.HandleFunc("GET /v1/admin/projects/{id}/alerts", h.handleListAlerts)
	mux.HandleFunc("POST /v1/admin/projects/{id}/alerts", h.handleCreateAlert)
	mux.HandleFunc("PUT /v1/admin/alerts/{aid}", h.handleUpdateAlert)
	mux.HandleFunc("DELETE /v1/admin/alerts/{aid}", h.handleDeleteAlert)
	mux.HandleFunc("POST /v1/admin/alerts/{aid}/test", h.handleTestAlert)
	mux.HandleFunc("GET /v1/admin/alerts/{aid}/events", h.handleAlertEvents)
	mux.HandleFunc("GET /v1/admin/demo", h.instanceAdmin(h.handleDemoStatus))
	mux.HandleFunc("POST /v1/admin/demo", h.instanceAdmin(h.handleDemoCreate))

	// Team (owners and admins).
	mux.HandleFunc("GET /v1/admin/users", h.instanceAdmin(h.handleListUsers))
	mux.HandleFunc("PATCH /v1/admin/users/{uid}", h.instanceAdmin(h.handleUpdateUser))
	mux.HandleFunc("DELETE /v1/admin/users/{uid}", h.instanceAdmin(h.handleDeleteUser))
	mux.HandleFunc("PUT /v1/admin/users/{uid}/projects/{pid}", h.instanceAdmin(h.handleSetMembership))
	mux.HandleFunc("POST /v1/admin/users/{uid}/reset", h.instanceAdmin(h.handleResetLink))
	mux.HandleFunc("POST /v1/admin/invites", h.instanceAdmin(h.handleCreateInvite))
	mux.HandleFunc("DELETE /v1/admin/invites/{iid}", h.instanceAdmin(h.handleDeleteInvite))
	mux.HandleFunc("GET /v1/admin/audit", h.instanceAdmin(h.handleAudit))

	// Control panel (owners and admins).
	mux.HandleFunc("GET /v1/admin/system", h.instanceAdmin(h.handleSystem))
	mux.HandleFunc("PUT /v1/admin/system/settings", h.instanceAdmin(h.handleUpdateTuning))
	mux.HandleFunc("POST /v1/admin/system/actions", h.instanceAdmin(h.handleSystemAction))
	mux.HandleFunc("POST /v1/admin/system/test-email", h.instanceAdmin(h.handleTestEmail))
}

func (h *Handler) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

// ---- unified query ----

// queryRequest is the body of POST /v1/query. Fields are shared between report types where the meaning is the
// same (filters, group_by, compare); each type reads what it needs.
type queryRequest struct {
	Type string `json:"type"` // trends | funnel | retention | active | flows | lifecycle | frequency | sessions | experiment
	// Unit counts groups of this type ("company") instead of people: unique companies, company funnels and retention.
	Unit string `json:"unit"`
	From string `json:"from"`
	To   string `json:"to"`

	Filters     []query.Filter `json:"filters"`
	GroupBy     string         `json:"group_by"`
	Compare     bool           `json:"compare"`
	Granularity string         `json:"granularity"`

	// trends
	Series      []query.Metric `json:"series"`
	Formula     string         `json:"formula"`
	Leaderboard bool           `json:"leaderboard"`
	Event       string         `json:"event"`   // legacy single-metric trends; frequency; flows anchor
	Measure     string         `json:"measure"` // legacy single-metric trends

	// funnel
	Steps         []string `json:"steps"`
	WindowSeconds uint64   `json:"window_seconds"`
	Exclude       []string `json:"exclude"`
	// funnel_correlation: compare people who reached step correlate_from with those who went on to correlate_to
	CorrelateFrom int `json:"correlate_from"`
	CorrelateTo   int `json:"correlate_to"`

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

	// sessions
	EntryBy string `json:"entry_by"`

	// experiment
	ExposureEvent   string `json:"exposure_event"`
	VariantBy       string `json:"variant_by"`
	ConversionEvent string `json:"conversion_event"`
	WindowDays      int    `json:"window_days"`
	Control         string `json:"control"`
}

// NewQ binds a query to a project: cohort filters may only use that project's cohorts, and the project's
// merged event names apply.
func (h *Handler) NewQ(ctx context.Context, projectID string) *query.Q {
	var merges map[string]string
	loc := time.UTC
	firstSeen := false
	if h.meta != nil {
		firstSeen = h.meta.FirstSeenReady(ctx)
		var err error
		if merges, err = h.meta.Merges(ctx, projectID); err != nil {
			log.Printf("event merges for %s: %v (reporting without them)", projectID, err)
		}
		if loc, err = h.meta.ProjectZone(ctx, projectID); err != nil {
			log.Printf("time zone of %s: %v (reporting in UTC)", projectID, err)
		}
	}
	return &query.Q{
		Conn:      h.conn,
		Project:   projectID,
		Merges:    merges,
		Loc:       loc,
		FirstSeen: firstSeen,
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
	projectID, ok := h.projectFor(w, r)
	if !ok {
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
	ctx, cancel := h.analyticsCtx(r)
	defer cancel()
	q := h.NewQ(ctx, projectID)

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

// runQuery runs a report, reusing the result of the same report from the last minute (see resultCache). The range
// is taken to the minute, so a dashboard reopened within the minute asks for the same thing.
func (h *Handler) runQuery(ctx context.Context, q *query.Q, body queryRequest, from, to time.Time) (any, error) {
	from, to = from.Truncate(time.Minute), to.Truncate(time.Minute)
	if !to.After(from) {
		return h.execQuery(ctx, q, body, from, to)
	}
	key, err := resultKey(q.Project, q.Merges, q.Loc.String(), body, from, to)
	if err != nil {
		return nil, err
	}
	return h.results.get(ctx, key, func() (any, error) { return h.execQuery(ctx, q, body, from, to) })
}

func (h *Handler) execQuery(ctx context.Context, q *query.Q, body queryRequest, from, to time.Time) (result any, err error) {
	if body.Unit != "" && !query.ValidGroupType(body.Unit) {
		return nil, fmt.Errorf("%w: unknown group type %q", query.ErrInvalid, body.Unit)
	}
	q.Unit = body.Unit
	switch body.Type {
	case "trends":
		result, err = q.Trends(ctx, query.TrendsSpec{
			Series: body.Series, Formula: body.Formula, Filters: body.Filters, GroupBy: body.GroupBy,
			Granularity: body.Granularity, Compare: body.Compare, Event: body.Event, Measure: body.Measure,
			Leaderboard: body.Leaderboard,
		}, from, to)
	case "funnel":
		result, err = q.Funnel(ctx, query.FunnelSpec{Steps: body.Steps, WindowSeconds: body.WindowSeconds, Filters: body.Filters, GroupBy: body.GroupBy, Exclude: body.Exclude}, from, to)
	case "funnel_correlation":
		result, err = q.FunnelCorrelation(ctx, query.CorrelationSpec{
			Funnel: query.FunnelSpec{Steps: body.Steps, WindowSeconds: body.WindowSeconds, Filters: body.Filters, Exclude: body.Exclude},
			From:   body.CorrelateFrom, To: body.CorrelateTo,
		}, from, to)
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
	case "lifecycle":
		result, err = q.Lifecycle(ctx, query.LifecycleSpec{Events: body.Events, Filters: body.Filters, Period: body.Period}, from, to)
	case "frequency":
		result, err = q.Frequency(ctx, query.FrequencySpec{Event: body.Event, Filters: body.Filters, Measure: body.Measure}, from, to)
	case "sessions":
		result, err = q.Sessions(ctx, query.SessionsSpec{Filters: body.Filters, Granularity: body.Granularity, EntryBy: body.EntryBy}, from, to)
	case "experiment":
		result, err = q.Experiment(ctx, query.ExperimentSpec{
			Exposure: body.ExposureEvent, Variant: body.VariantBy, Conversion: body.ConversionEvent,
			WindowDays: body.WindowDays, Control: body.Control, Filters: body.Filters,
		}, from, to)
	default:
		err = errors.Join(query.ErrInvalid, errors.New("type must be trends, funnel, funnel_correlation, retention, active, flows, lifecycle, frequency, sessions or experiment"))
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
	projectID, ok := h.projectFor(w, r)
	if !ok {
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
	ctx, cancel := h.analyticsCtx(r)
	defer cancel()
	q := h.NewQ(ctx, projectID)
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
	projectID, ok := h.projectFor(w, r)
	if !ok {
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

	ctx, cancel := h.analyticsCtx(r)
	defer cancel()
	res, err := h.NewQ(ctx, projectID).Trends(ctx, query.TrendsSpec{Event: eventName, Granularity: granularity}, from, to)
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
	projectID, ok := h.projectFor(w, r)
	if !ok {
		return
	}
	from, to, err := parseRange(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	ctx, cancel := h.analyticsCtx(r)
	defer cancel()
	res, err := h.NewQ(ctx, projectID).Active(ctx, query.ActiveSpec{}, from, to)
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
	projectID, ok := h.projectFor(w, r)
	if !ok {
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
	ctx, cancel := h.analyticsCtx(r)
	defer cancel()
	res, err := h.NewQ(ctx, projectID).Funnel(ctx, query.FunnelSpec{Steps: body.Steps, WindowSeconds: body.WindowSeconds}, from, to)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{
		"project_id": projectID, "window_seconds": body.WindowSeconds, "from": from, "to": to, "steps": res.Steps,
	})
}

// ---- metadata for the query builder ----

func (h *Handler) handleMetaProperties(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := h.analyticsCtx(r)
	defer cancel()
	keys, err := query.PropertyKeys(ctx, h.conn, projectID, r.URL.Query().Get("event"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"properties": keys})
}

func (h *Handler) handleMetaValues(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectFor(w, r)
	if !ok {
		return
	}
	ctx, cancel := h.analyticsCtx(r)
	defer cancel()
	vals, err := query.PropertyValues(ctx, h.conn, projectID, r.URL.Query().Get("event"), r.URL.Query().Get("field"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"values": vals})
}

func (h *Handler) handleMetaSchema(w http.ResponseWriter, r *http.Request) {
	projectID, ok := h.projectFor(w, r)
	if !ok {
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
	ctx, cancel := h.analyticsCtx(r)
	defer cancel()
	events, err := h.NewQ(ctx, projectID).Schema(ctx, from)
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
	if to.Sub(from) > maxRange {
		return time.Time{}, time.Time{}, errRangeTooLong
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
