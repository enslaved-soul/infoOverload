//go:build integration

package query

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

// Groups against real ClickHouse. Two companies and one person without one:
//
//	acme    u1 signs up (D3) and buys (D1); u2 signs up (D2)      plan pro, name Acme
//	globex  u3 signs up (D2)                                       plan free
//	(none)  u4 signs up (D1)
//
//	CLICKHOUSE_ADDR=localhost:9001 CLICKHOUSE_PASSWORD=dev go test -tags integration ./internal/query/ -run Groups
func TestIntegrationGroups(t *testing.T) {
	ctx := context.Background()
	addr, pw := os.Getenv("CLICKHOUSE_ADDR"), os.Getenv("CLICKHOUSE_PASSWORD")
	if addr == "" {
		addr = "localhost:9001"
	}
	if pw == "" {
		pw = "dev"
	}
	conn, err := clickhouse.Open(&clickhouse.Options{Addr: []string{addr}, Auth: clickhouse.Auth{Database: "default", Username: "default", Password: pw}})
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Ping(ctx); err != nil {
		t.Skipf("no ClickHouse at %s: %v", addr, err)
	}
	// The dev stack may predate groups: add what the services would.
	for _, ddl := range []string{
		`ALTER TABLE events ADD COLUMN IF NOT EXISTS groups Map(LowCardinality(String), String)`,
		`CREATE TABLE IF NOT EXISTS group_props (project_id LowCardinality(String), group_type LowCardinality(String), group_key String,
			key String, value String, ts DateTime64(3, 'UTC')) ENGINE = ReplacingMergeTree(ts) ORDER BY (project_id, group_type, group_key, key)`,
	} {
		if err := conn.Exec(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	project := "itg_" + hex.EncodeToString(b)
	now := time.Now().UTC()
	type row struct {
		name, user, company string
		daysAgo             int
	}
	batch, err := conn.PrepareBatch(ctx, "INSERT INTO events (project_id, event_id, event_type, event_name, ts, user_id, anon_id, session_id, platform, app_version, os_version, device_model, props, groups)")
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range []row{{"signup", "u1", "acme", 3}, {"purchase", "u1", "acme", 1}, {"signup", "u2", "acme", 2}, {"signup", "u3", "globex", 2}, {"signup", "u4", "", 1}} {
		g := map[string]string{}
		if r.company != "" {
			g["company"] = r.company
		}
		if err := batch.Append(project, project+string(rune('a'+i)), "track", r.name, now.AddDate(0, 0, -r.daysAgo), r.user, "", "", "web", "", "", "", "{}", g); err != nil {
			t.Fatal(err)
		}
	}
	if err := batch.Send(); err != nil {
		t.Fatal(err)
	}
	props, err := conn.PrepareBatch(ctx, "INSERT INTO group_props (project_id, group_type, group_key, key, value, ts)")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range [][3]string{{"acme", "plan", "pro"}, {"acme", "name", "Acme"}, {"globex", "plan", "free"}} {
		if err := props.Append(project, "company", p[0], p[1], p[2], now); err != nil {
			t.Fatal(err)
		}
	}
	if err := props.Send(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = conn.Exec(context.Background(), "ALTER TABLE events DELETE WHERE project_id = ?", project)
		_ = conn.Exec(context.Background(), "ALTER TABLE group_props DELETE WHERE project_id = ?", project)
	})

	from, to := now.AddDate(0, 0, -7), now.Add(time.Minute)
	q := &Q{Conn: conn, Project: project}
	total := func(unit string, m Metric, groupBy string, filters []Filter) map[string]float64 {
		t.Helper()
		q.Unit = unit
		res, err := q.Trends(ctx, TrendsSpec{Series: []Metric{m}, GroupBy: groupBy, Filters: filters, Granularity: "day"}, from, to)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]float64{}
		for _, s := range res.Series {
			out[s.Group] = s.Total
		}
		return out
	}
	signups := Metric{Event: "signup", Measure: "unique_users"}

	if got := total("", signups, "", nil)[""]; got != 4 {
		t.Errorf("people who signed up = %v, want 4", got)
	}
	if got := total("company", signups, "", nil)[""]; got != 2 {
		t.Errorf("companies that signed up = %v, want 2 (the person without one doesn't count)", got)
	}
	byPlan := total("", signups, "group.company.plan", nil)
	if byPlan["pro"] != 2 || byPlan["free"] != 1 || byPlan["(none)"] != 1 {
		t.Errorf("people by company plan = %v, want pro 2, free 1, none 1", byPlan)
	}
	if got := total("company", signups, "", []Filter{{Field: "group.company.plan", Op: "eq", Value: "pro"}})[""]; got != 1 {
		t.Errorf("pro companies = %v, want 1", got)
	}
	byCompany := total("", Metric{Measure: "total"}, "group.company", nil)
	if byCompany["acme"] != 3 || byCompany["globex"] != 1 {
		t.Errorf("events by company = %v", byCompany)
	}

	q.Unit = "company"
	f, err := q.Funnel(ctx, FunnelSpec{Steps: []string{"signup", "purchase"}, WindowSeconds: 7 * 86400}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if f.Steps[0].Users != 2 || f.Steps[1].Users != 1 {
		t.Errorf("company funnel = %d → %d, want 2 → 1", f.Steps[0].Users, f.Steps[1].Users)
	}
	q.Cohort = func(context.Context, string) (*CohortDef, error) { return &CohortDef{}, nil }
	if _, err := q.Trends(ctx, TrendsSpec{Series: []Metric{signups}, Filters: []Filter{{Field: "cohort", Op: "in", Value: "c1"}}}, from, to); !errors.Is(err, ErrInvalid) {
		t.Errorf("a cohort filter while counting companies: %v, want ErrInvalid", err)
	}
	if _, err := q.Trends(ctx, TrendsSpec{Series: []Metric{signups}, Filters: []Filter{{Field: "user.plan", Op: "eq", Value: "x"}}}, from, to); !errors.Is(err, ErrInvalid) {
		t.Errorf("a person property while counting companies: %v, want ErrInvalid", err)
	}
	q.Unit = ""
	if _, err := q.Trends(ctx, TrendsSpec{Series: []Metric{signups}, Filters: []Filter{{Field: "group.company.plan", Op: "eq", Value: "pro"}, {Field: "group.team.size", Op: "eq", Value: "1"}}}, from, to); !errors.Is(err, ErrInvalid) {
		t.Errorf("properties of two group types: %v, want ErrInvalid", err)
	}

	list, err := q.Groups(ctx, GroupsSpec{Type: "company"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != 2 || len(list.Groups) != 2 {
		t.Fatalf("groups = %+v", list)
	}
	for _, g := range list.Groups {
		switch g.Key {
		case "acme":
			if g.People != 2 || g.Events != 3 || g.Props["plan"] != "pro" {
				t.Errorf("acme = %+v", g)
			}
		case "globex":
			if g.People != 1 || g.Events != 1 || g.Props["plan"] != "free" {
				t.Errorf("globex = %+v", g)
			}
		}
	}
	if s, err := q.Groups(ctx, GroupsSpec{Type: "company", Search: "Acme"}, from, to); err != nil || len(s.Groups) != 1 || s.Groups[0].Key != "acme" {
		t.Errorf("search by a property value = %+v, %v", s, err)
	}
	p, err := q.GroupProfile(ctx, "company", "acme")
	if err != nil {
		t.Fatal(err)
	}
	if p.Props["name"] != "Acme" || p.Events != 3 || len(p.People) != 2 || len(p.TopEvents) != 2 || p.FirstSeen == nil {
		t.Errorf("acme profile = %+v", p)
	}
	types, err := GroupTypes(ctx, conn, project)
	if err != nil || len(types) != 1 || types[0].Type != "company" || types[0].Groups != 2 || len(types[0].Properties) != 2 {
		t.Errorf("group types = %+v, %v", types, err)
	}
	if vals, err := PropertyValues(ctx, conn, project, "", "group.company.plan"); err != nil || len(vals) != 2 {
		t.Errorf("plan values = %v, %v", vals, err)
	}
}
