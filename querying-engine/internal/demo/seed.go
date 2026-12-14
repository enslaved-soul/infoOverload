package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
)

const (
	ProjectID   = "p_demo"
	ProjectName = "Demo"
	DefaultDays = 90
	batchSize   = 50_000
)

// Seeder creates and maintains the Demo project. Events are written straight to ClickHouse (not through the
// ingest pipeline): the data is generated server-side, and the identities materialized view still runs on insert.
type Seeder struct {
	Conn driver.Conn
	Meta *meta.Store

	mu     sync.Mutex
	status Status
}

type Status struct {
	State   string    `json:"state"` // idle | running | done | failed
	Events  int       `json:"events"`
	Error   string    `json:"error,omitempty"`
	Started time.Time `json:"started,omitzero"`
	Ended   time.Time `json:"ended,omitzero"`
}

func (s *Seeder) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.State == "" {
		return Status{State: "idle"}
	}
	return s.status
}

func (s *Seeder) set(f func(*Status)) {
	s.mu.Lock()
	f(&s.status)
	s.mu.Unlock()
}

// Start runs Create in the background; it returns false if a run is already in progress.
func (s *Seeder) Start(days int) bool {
	s.mu.Lock()
	if s.status.State == "running" {
		s.mu.Unlock()
		return false
	}
	s.status = Status{State: "running", Started: time.Now().UTC()}
	s.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		n, err := s.Create(ctx, days, time.Now().UTC())
		s.set(func(st *Status) {
			st.Events, st.Ended = n, time.Now().UTC()
			if err != nil {
				st.State, st.Error = "failed", err.Error()
				log.Printf("demo: %v", err)
			} else {
				st.State = "done"
			}
		})
	}()
	return true
}

// Create (re)builds the Demo project: `days` of history ending now, plus saved cohorts and a dashboard.
// Anything previously in the Demo project is replaced. Returns the number of events written.
func (s *Seeder) Create(ctx context.Context, days int, now time.Time) (int, error) {
	if days <= 0 {
		days = DefaultDays
	}
	if days > 365 {
		return 0, fmt.Errorf("days must be at most 365")
	}
	if _, err := s.Meta.EnsureProject(ctx, ProjectID, ProjectName); err != nil {
		return 0, err
	}
	if err := s.Meta.ClearProjectContent(ctx, ProjectID); err != nil {
		return 0, fmt.Errorf("clearing the previous demo: %w", err)
	}
	m := DefaultModel(now.Add(-time.Duration(days) * day))
	n, err := s.write(ctx, m, m.Launch.Add(-time.Second), now)
	if err != nil {
		return n, err
	}
	if err := s.saveReports(ctx); err != nil {
		return n, err
	}
	log.Printf("demo: created project %s with %d events over %d days", ProjectID, n, days)
	return n, nil
}

// TopUp continues the simulation from the newest stored demo event up to now, so the demo never goes stale.
// It is a no-op when there is no demo data. Safe to call repeatedly (single query replica).
func (s *Seeder) TopUp(ctx context.Context, now time.Time) (int, error) {
	var first, last time.Time
	var count uint64
	if err := s.Conn.QueryRow(ctx, `SELECT count(), min(ts), max(ts) FROM events WHERE project_id = ?`, ProjectID).Scan(&count, &first, &last); err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, nil
	}
	return s.write(ctx, DefaultModel(first), last, now)
}

func (s *Seeder) write(ctx context.Context, m Model, from, to time.Time) (int, error) {
	const insert = `INSERT INTO events (project_id, event_id, event_type, event_name, ts, user_id, anon_id, session_id, platform, app_version, os_version, device_model, props, groups)`
	batch, err := s.Conn.PrepareBatch(ctx, insert)
	if err != nil {
		return 0, err
	}
	total, pending := 0, 0
	var werr error
	m.Generate(from, to, func(e Event) {
		if werr != nil {
			return
		}
		if werr = batch.Append(ProjectID, e.ID, e.Type, e.Name, e.TS, e.UserID, e.AnonID, e.SessionID, e.Platform, e.AppVersion, e.OS, e.Device, e.Props, groupsOf(e)); werr != nil {
			return
		}
		total++
		if pending++; pending == batchSize {
			if werr = batch.Send(); werr != nil {
				return
			}
			pending = 0
			s.set(func(st *Status) { st.Events = total })
			batch, werr = s.Conn.PrepareBatch(ctx, insert)
		}
	})
	if werr != nil {
		return total, werr
	}
	if pending > 0 {
		if err := batch.Send(); err != nil {
			return total, err
		}
	} else {
		_ = batch.Abort()
	}
	return total, nil
}

// groupsOf is the event's groups for the Map column, which takes an empty map rather than nil.
func groupsOf(e Event) map[string]string {
	if e.Groups == nil {
		return map[string]string{}
	}
	return e.Groups
}

// ---- saved cohorts and dashboard ----

func did(event string, days, count int) map[string]any {
	return map[string]any{"type": "did", "event": event, "op": "gte", "count": count, "days": days, "filters": []any{}}
}

func metric(event, measure, property string) map[string]any {
	return map[string]any{"event": event, "measure": measure, "property": property, "filters": []any{}}
}

// report returns a dashboard report in the dashboard's stored shape, with overrides per section.
func report(kind, rng string, sections map[string]map[string]any) map[string]any {
	r := map[string]any{
		"type": kind, "range": rng,
		"trends":    map[string]any{"series": []any{metric("", "total", "")}, "formula": "", "filters": []any{}, "group_by": "", "granularity": "day", "compare": false},
		"funnel":    map[string]any{"steps": []any{"", ""}, "window_days": 7, "filters": []any{}, "group_by": ""},
		"retention": map[string]any{"start_event": "", "return_event": "", "period": "week", "periods": 8, "mode": "first_time", "filters": []any{}},
		"active":    map[string]any{"events": []any{}, "filters": []any{}, "compare": true},
	}
	for k, v := range sections {
		sec := r[k].(map[string]any)
		for kk, vv := range v {
			sec[kk] = vv
		}
	}
	return r
}

// withUnit makes a report count groups of that type (e.g. companies) instead of people.
func withUnit(unit string, r map[string]any) map[string]any {
	r["unit"] = unit
	return r
}

func (s *Seeder) saveReports(ctx context.Context) error {
	cohorts := []struct {
		name string
		def  map[string]any
	}{
		{"Buyers", map[string]any{"match": "all", "conditions": []any{did("purchase", 30, 1)}}},
		{"Repeat buyers", map[string]any{"match": "all", "conditions": []any{did("purchase", 60, 2)}}},
		{"Regulars", map[string]any{"match": "all", "conditions": []any{did("", 30, 40)}}},
		{"Signed up, never bought", map[string]any{"match": "all", "conditions": []any{did("signup", 90, 1), map[string]any{"type": "did_not", "event": "purchase", "days": 90, "filters": []any{}}}}},
		{"At risk of churning", map[string]any{"match": "all", "conditions": []any{did("", 30, 1), map[string]any{"type": "did_not", "event": "", "days": 7, "filters": []any{}}}}},
		{"New this week", map[string]any{"match": "all", "conditions": []any{map[string]any{"type": "first_seen", "days": 7, "filters": []any{}}}}},
	}
	for _, c := range cohorts {
		raw, _ := json.Marshal(c.def)
		if _, err := s.Meta.CreateCohort(ctx, ProjectID, c.name, raw); err != nil {
			return err
		}
	}

	items := []struct {
		title string
		r     map[string]any
	}{
		{"Visitor to buyer conversion (%)", report("trends", "30d", map[string]map[string]any{"trends": {
			"series": []any{metric("", "unique_users", ""), metric("purchase", "unique_users", "")}, "formula": "B / A * 100", "compare": true}})},
		{"Revenue per buyer", report("trends", "30d", map[string]map[string]any{"trends": {
			"series": []any{metric("purchase", "sum", "props.amount"), metric("purchase", "unique_users", "")}, "formula": "A / B", "compare": true}})},
		{"Sign-up to purchase, by platform", report("funnel", "30d", map[string]map[string]any{"funnel": {
			"steps": []any{"signup", "checkout_started", "purchase"}, "window_days": 14, "group_by": "platform"}})},
		{"Active users", report("active", "30d", nil)},
		{"New-user retention (weekly)", report("retention", "90d", nil)},
		{"Revenue by plan", report("trends", "90d", map[string]map[string]any{"trends": {
			"series": []any{metric("purchase", "sum", "props.amount")}, "group_by": "props.plan", "granularity": "week"}})},
		{"Active companies by industry", withUnit("company", report("trends", "90d", map[string]map[string]any{"trends": {
			"series": []any{metric("", "unique_users", "")}, "group_by": "group.company.industry", "granularity": "week"}}))},
	}
	d, err := s.Meta.CreateDashboard(ctx, ProjectID, "Growth")
	if err != nil {
		return err
	}
	list := make([]map[string]any, len(items))
	for i, it := range items {
		list[i] = map[string]any{"id": fmt.Sprintf("demo-item-%d", i+1), "title": it.title, "report": it.r}
	}
	raw, _ := json.Marshal(list)
	_, err = s.Meta.UpdateDashboard(ctx, d.ID, "", raw)
	return err
}
