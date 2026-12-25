//go:build integration

// Runs every query type against a real ClickHouse with a small, hand-built project whose correct answers are
// worked out below. Needs the events table, the identities table and its materialized view (start the dev stack).
//
//	CLICKHOUSE_ADDR=localhost:9001 CLICKHOUSE_PASSWORD=dev go test -tags integration ./internal/query/
package query

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"math"
	"os"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

// The people (D = days ago; every event is at "now minus D days, minus a minute", so rolling windows such as
// "first seen in the last 3 days" have exact answers whatever time the test runs):
//
//	P1  anonymous a1 opens the app (D3), signs up and is identified as u1 (D2), buys for 100 (D1), opens the app as u1 (D1)
//	P2  anonymous a2, never identified: opens the app D2 and D1
//	P3  user u3 on two devices: device a3 opens the app (D10), device a4 opens the app (D1)
//	P4  anonymous a5 opens the app (D1), signs up as u4 (D1), buys for 50 (today)
//
// Without identity stitching P1 would be two people (a1 and u1) and P1's funnel would break at sign-up.
type ev struct {
	name, user, anon string
	daysAgo          int
	props            string
}

var people = []ev{
	{"app_opened", "", "a1", 3, `{}`},
	{"signup", "u1", "a1", 2, `{"plan":"pro"}`},
	{"purchase", "u1", "a1", 1, `{"amount":100}`},
	{"app_opened", "u1", "a1", 1, `{}`},
	{"app_opened", "", "a2", 2, `{}`},
	{"app_opened", "", "a2", 1, `{}`},
	{"app_opened", "u3", "a3", 10, `{}`},
	{"app_opened", "u3", "a4", 1, `{}`},
	{"app_opened", "", "a5", 1, `{}`},
	{"signup", "u4", "a5", 1, `{"plan":"free"}`},
	{"purchase", "u4", "a5", 0, `{"amount":50}`},
}

func setup(t *testing.T) (*Q, time.Time, time.Time) {
	addr := os.Getenv("CLICKHOUSE_ADDR")
	if addr == "" {
		addr = "localhost:9001"
	}
	pw := os.Getenv("CLICKHOUSE_PASSWORD")
	if pw == "" {
		pw = "dev"
	}
	conn, err := clickhouse.Open(&clickhouse.Options{Addr: []string{addr}, Auth: clickhouse.Auth{Database: "default", Username: "default", Password: pw}})
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Ping(context.Background()); err != nil {
		t.Skipf("no ClickHouse at %s: %v", addr, err)
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	project := "it_" + hex.EncodeToString(b)

	now := time.Now().UTC()
	today := now.Truncate(24 * time.Hour)
	if now.Sub(today) < 5*time.Minute {
		t.Skip("too close to midnight UTC: an event 'a day ago minus a minute' could land two calendar days back")
	}
	batch, err := conn.PrepareBatch(context.Background(), "INSERT INTO events (project_id, event_id, event_type, event_name, ts, user_id, anon_id, session_id, platform, app_version, os_version, device_model, props)")
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range people {
		ts := now.AddDate(0, 0, -e.daysAgo).Add(-time.Minute)
		if err := batch.Append(project, project+"-"+string(rune('a'+i)), "track", e.name, ts, e.user, e.anon, "s-"+e.anon, "web", "1.0", "", "", e.props); err != nil {
			t.Fatal(err)
		}
	}
	if err := batch.Send(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_ = conn.Exec(ctx, "ALTER TABLE events DELETE WHERE project_id = ?", project)
		_ = conn.Exec(ctx, "ALTER TABLE identities DELETE WHERE project_id = ?", project)
		_ = conn.Exec(ctx, "ALTER TABLE first_seen DELETE WHERE project_id = ?", project)
	})
	// The report range: the 7 calendar days ending now.
	return &Q{Conn: conn, Project: project, Now: now}, today.AddDate(0, 0, -6), now
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// bothFirstTimePaths runs a test computing first times from events and again from first_seen (filled by the
// worker's materialized view, when this ClickHouse has it): both must give the same answers.
func bothFirstTimePaths(t *testing.T, q *Q, run func(t *testing.T)) {
	t.Helper()
	var views uint64
	_ = q.Conn.QueryRow(context.Background(), `SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = 'first_seen_mv'`).Scan(&views)
	for _, fast := range []bool{false, true} {
		name := "from events"
		if fast {
			name = "from first_seen"
		}
		t.Run(name, func(t *testing.T) {
			if fast && views == 0 {
				t.Skip("the worker's first_seen view is not set up in this ClickHouse")
			}
			q.FirstSeen = fast
			run(t)
		})
	}
}

func TestIntegrationIdentityStitchingAndTrends(t *testing.T) {
	q, from, to := setup(t)
	ctx := context.Background()

	res, err := q.Trends(ctx, TrendsSpec{Series: []Metric{
		{Event: "app_opened", Measure: "unique_users"},
		{Event: "purchase", Measure: "unique_users"},
		{Event: "purchase", Measure: "sum", Property: "props.amount"},
		{Event: "purchase", Measure: "avg", Property: "props.amount"},
		{Event: "app_opened", Measure: "total"},
	}, Formula: "B / A"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]Series{}
	for _, s := range res.Series {
		byKey[s.Key] = s
	}
	// P3's D10 open is outside the range, but P3 also opened on D1: P1, P2, P3, P4 = 4 people.
	// Without stitching P1 counts twice (a1 on D3 and u1 on D1) and the answer would be 5.
	if got := byKey["A"].Total; got != 4 {
		t.Errorf("unique people who opened the app = %v, want 4", got)
	}
	// The daily uniques add up to more than 4 (P2 and P1 are active on several days); the headline must not.
	var sum float64
	for _, p := range byKey["A"].Points {
		sum += p.Value
	}
	if sum <= 4 {
		t.Errorf("sum of daily uniques = %v; expected > 4 for this data, so the test is meaningless", sum)
	}
	if got := byKey["B"].Total; got != 2 {
		t.Errorf("buyers = %v, want 2", got)
	}
	if got := byKey["C"].Total; got != 150 {
		t.Errorf("revenue = %v, want 150", got)
	}
	if got := byKey["D"].Total; got != 75 {
		t.Errorf("average order = %v, want 75", got)
	}
	if got := byKey["E"].Total; got != 6 { // opens in range: a1 D3, u1 D1, a2 D2, a2 D1, a4 D1, a5 D1
		t.Errorf("app opens = %v, want 6", got)
	}
	if got := byKey["formula"].Total; !near(got, 0.5) {
		t.Errorf("formula B/A = %v, want 0.5", got)
	}
}

func TestIntegrationFunnelNeedsStitching(t *testing.T) {
	q, from, to := setup(t)
	res, err := q.Funnel(context.Background(), FunnelSpec{Steps: []string{"app_opened", "signup", "purchase"}, GroupBy: "platform"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	// Starters in range: P1, P2, P3, P4. Signed up: P1 (anonymous open, identified signup) and P4. Bought: P1 and P4.
	want := []uint64{4, 2, 2}
	for i, s := range res.Steps {
		if s.Users != want[i] {
			t.Errorf("step %d (%s) = %d people, want %d", i+1, s.EventName, s.Users, want[i])
		}
	}
	if len(res.Breakdown) != 1 || res.Breakdown[0].Group != "web" || res.Breakdown[0].Steps[2].Users != 2 {
		t.Errorf("breakdown = %+v", res.Breakdown)
	}
}

func TestIntegrationActiveUsers(t *testing.T) {
	q, from, to := setup(t)
	bothFirstTimePaths(t, q, func(t *testing.T) {
		res, err := q.Active(context.Background(), ActiveSpec{Compare: true}, from, to)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Points) != 7 {
			t.Fatalf("%d days, want 7", len(res.Points))
		}
		day := func(ago int) ActivePoint { return res.Points[len(res.Points)-1-ago] }
		if p := day(1); p.DAU != 4 { // P1 (u1), P2, P3 (a4), P4 all active on D1
			t.Errorf("DAU D1 = %d, want 4", p.DAU)
		}
		if p := day(0); p.DAU != 1 || p.WAU != 4 || p.MAU != 4 { // only P4 today; the week and month hold everyone
			t.Errorf("today DAU/WAU/MAU = %d/%d/%d, want 1/4/4", p.DAU, p.WAU, p.MAU)
		}
		if p := day(0); !near(p.Stickiness, 0.25) {
			t.Errorf("stickiness today = %v, want 0.25", p.Stickiness)
		}
		// First event ever: P1 D3, P2 D2, P4 D1 are inside the range; P3's first was D10, before it.
		if res.Summary.NewUsers != 3 || day(3).NewUsers != 1 || day(2).NewUsers != 1 || day(1).NewUsers != 1 {
			t.Errorf("new users: total %d, D3 %d, D2 %d, D1 %d; want 3,1,1,1", res.Summary.NewUsers, day(3).NewUsers, day(2).NewUsers, day(1).NewUsers)
		}
		if res.Summary.ActiveUsers != 4 {
			t.Errorf("active people in range = %d, want 4", res.Summary.ActiveUsers)
		}
		if res.Previous == nil || res.Previous.ActiveUsers != 1 { // the 7 days before: only P3 (D10)
			t.Errorf("previous period = %+v, want 1 active person", res.Previous)
		}
	})
}

func TestIntegrationRetentionFirstTimeVsRecurring(t *testing.T) {
	q, from, to := setup(t)
	bothFirstTimePaths(t, q, func(t *testing.T) {
		ctx := context.Background()
		size := func(cs []RetentionCohort) (n uint64) {
			for _, c := range cs {
				n += c.Size
			}
			return
		}
		first, err := q.Retention(ctx, RetentionSpec{StartEvent: "app_opened", ReturnEvent: "app_opened", Periods: 5}, from, to)
		if err != nil {
			t.Fatal(err)
		}
		recurring, err := q.Retention(ctx, RetentionSpec{StartEvent: "app_opened", ReturnEvent: "app_opened", Periods: 5, Mode: "recurring"}, from, to)
		if err != nil {
			t.Fatal(err)
		}
		// first_time leaves out P3, whose first open was D10; recurring counts P3's D1 open.
		if size(first) != 3 || size(recurring) != 4 {
			t.Errorf("cohort sizes first_time=%d recurring=%d, want 3 and 4", size(first), size(recurring))
		}
		// P1's cohort is D3 (anonymous open); P1 came back on D1 (as u1), which is period 2.
		for _, c := range first {
			if c.Cohort.Equal(to.Truncate(24*time.Hour).AddDate(0, 0, -3)) {
				if c.Size != 1 || c.Retained[2] == nil || *c.Retained[2] != 1 {
					t.Errorf("D3 cohort = size %d, retained %v; want P1 back in period 2", c.Size, c.Retained)
				}
			}
		}
	})
}

func TestIntegrationCohorts(t *testing.T) {
	q, from, to := setup(t)
	ctx := context.Background()
	cases := []struct {
		name string
		def  CohortDef
		want uint64
	}{
		{"bought in the last 30 days", CohortDef{Conditions: []CohortCondition{{Type: "did", Event: "purchase", Days: 30}}}, 2},
		{"opened but never bought", CohortDef{Conditions: []CohortCondition{{Type: "did", Event: "app_opened", Days: 30}, {Type: "did_not", Event: "purchase", Days: 30}}}, 2},
		{"new in the last 5 days", CohortDef{Conditions: []CohortCondition{{Type: "first_seen", Days: 5}}}, 3},
		{"opened at least twice", CohortDef{Conditions: []CohortCondition{{Type: "did", Event: "app_opened", Op: "gte", Count: 2, Days: 30}}}, 3}, // P1, P2, P3
		{"pro plan signups", CohortDef{Conditions: []CohortCondition{{Type: "did", Event: "signup", Days: 30, Filters: []Filter{{Field: "props.plan", Op: "eq", Value: "pro"}}}}}, 1},
		// P2 first appeared 2 days (+1 min) ago: inside a 3-day window. P1 first appeared 3 days (+1 min) ago: outside.
		{"bought or new", CohortDef{Match: "any", Conditions: []CohortCondition{{Type: "did", Event: "purchase", Days: 30}, {Type: "first_seen", Days: 3}}}, 3}, // u1, u4, a2
		{"new in exactly the last 3 days", CohortDef{Conditions: []CohortCondition{{Type: "first_seen", Days: 3}}}, 2},                                          // a2, u4
	}
	bothFirstTimePaths(t, q, func(t *testing.T) {
		for _, c := range cases {
			p, err := q.PreviewCohort(ctx, c.def)
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			if p.Size != c.want {
				t.Errorf("%s: %d people %v, want %d", c.name, p.Size, p.Sample, c.want)
			}
		}
	})

	// A cohort used as a filter: unique openers who never bought = P2, P3.
	q.Cohort = func(_ context.Context, id string) (*CohortDef, error) {
		return &CohortDef{Conditions: []CohortCondition{{Type: "did", Event: "purchase", Days: 30}}}, nil
	}
	res, err := q.Trends(ctx, TrendsSpec{Series: []Metric{{Event: "app_opened", Measure: "unique_users"}}, Filters: []Filter{{Field: "cohort", Op: "not_in", Value: "buyers"}}}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Series[0].Total; got != 2 {
		t.Errorf("openers not in the buyers cohort = %v, want 2", got)
	}
}
