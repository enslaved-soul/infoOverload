//go:build integration

// Lifecycle, frequency, sessions, the breakdown leaderboard, experiments and merged event names, against a
// real ClickHouse, on a small set of events whose answers are worked out by hand below.
//
//	CLICKHOUSE_ADDR=localhost:9001 CLICKHOUSE_PASSWORD=dev go test -tags integration ./internal/query/
package query

import (
	"context"
	"math"
	"os"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

type aev struct {
	user, name, session string
	day                 int           // days after D0 (negative = before the range)
	at                  time.Duration // time of day
	props               string
}

// D0..D3 is the range (4 days). People P1..P3 open the app (app_open) on these days:
//
//	P1: D0, D1, D3      P2: D-3 (before the range), D1      P3: D0, D1
//
// Sessions (with a page path on every event; S1 and S3 also carry a utm_source):
//
//	S1 P1 D0: app_open /home 12:00, page_view /pricing 12:01, purchase /checkout 12:05   (3 events, 300 s)
//	S3 P3 D0: app_open /blog 12:00, page_view /home 12:02                                 (2 events, 120 s)
//	S2 P1 D1, S4 P1 D3, S5 P2 D1, S7 P3 D1: app_open /home only                          (bounces)
//
// The experiment (no session ids, so it doesn't touch the session numbers): paywall_view carries the variant.
//
//	E1 A, buys 1h later            E2 A, never buys
//	E3 B, bought 1h *before*       E4 B, buys 2 days later       E5 B, then sees A, buys 1h later
//
// Merged names: P1 sends video_play, P2 sends "Video Play".
var analysisEvents = []aev{
	{"P1", "app_open", "S1", 0, 12 * time.Hour, `{"path":"/home","utm_source":"google"}`},
	{"P1", "page_view", "S1", 0, 12*time.Hour + time.Minute, `{"path":"/pricing"}`},
	{"P1", "purchase", "S1", 0, 12*time.Hour + 5*time.Minute, `{"path":"/checkout"}`},
	{"P1", "app_open", "S2", 1, 12 * time.Hour, `{"path":"/home"}`},
	{"P1", "app_open", "S4", 3, 12 * time.Hour, `{"path":"/home"}`},
	{"P2", "app_open", "S6", -3, 12 * time.Hour, `{"path":"/home"}`},
	{"P2", "app_open", "S5", 1, 12 * time.Hour, `{"path":"/home"}`},
	{"P3", "app_open", "S3", 0, 12 * time.Hour, `{"path":"/blog","utm_source":"twitter"}`},
	{"P3", "page_view", "S3", 0, 12*time.Hour + 2*time.Minute, `{"path":"/home"}`},
	{"P3", "app_open", "S7", 1, 12 * time.Hour, `{"path":"/home"}`},

	{"E1", "paywall_view", "", 0, 10 * time.Hour, `{"variant":"A"}`},
	{"E1", "buy", "", 0, 11 * time.Hour, `{}`},
	{"E2", "paywall_view", "", 0, 10 * time.Hour, `{"variant":"A"}`},
	{"E3", "buy", "", 0, 9 * time.Hour, `{}`},
	{"E3", "paywall_view", "", 0, 10 * time.Hour, `{"variant":"B"}`},
	{"E4", "paywall_view", "", 0, 10 * time.Hour, `{"variant":"B"}`},
	{"E4", "buy", "", 2, 10 * time.Hour, `{}`},
	{"E5", "paywall_view", "", 0, 10 * time.Hour, `{"variant":"B"}`},
	{"E5", "paywall_view", "", 0, 10*time.Hour + time.Minute, `{"variant":"A"}`},
	{"E5", "buy", "", 0, 11 * time.Hour, `{}`},

	{"P1", "video_play", "", 0, 13 * time.Hour, `{}`},
	{"P2", "Video Play", "", 1, 13 * time.Hour, `{}`},
}

func setupAnalysis(t *testing.T) (*Q, time.Time, time.Time) {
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
	project := "ita_" + time.Now().Format("150405.000000")
	d0 := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -10)
	batch, err := conn.PrepareBatch(context.Background(), "INSERT INTO events (project_id, event_id, event_type, event_name, ts, user_id, anon_id, session_id, platform, app_version, os_version, device_model, props)")
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range analysisEvents {
		ts := d0.AddDate(0, 0, e.day).Add(e.at)
		if err := batch.Append(project, project+"-"+string(rune('A'+i)), "track", e.name, ts, e.user, "a-"+e.user, e.session, "web", "1.0", "", "", e.props); err != nil {
			t.Fatal(err)
		}
	}
	if err := batch.Send(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		for _, tbl := range []string{"events", "identities", "person_props", "first_seen"} {
			_ = conn.Exec(ctx, "ALTER TABLE "+tbl+" DELETE WHERE project_id = ?", project)
		}
	})
	return &Q{Conn: conn, Project: project}, d0, d0.AddDate(0, 0, 4)
}

func TestIntegrationLifecycle(t *testing.T) {
	q, from, to := setupAnalysis(t)
	bothFirstTimePaths(t, q, func(t *testing.T) {
		r, err := q.Lifecycle(context.Background(), LifecycleSpec{Events: []string{"app_open"}, Period: "day"}, from, to)
		if err != nil {
			t.Fatal(err)
		}
		want := [][4]uint64{ // new, returning, resurrected, dormant
			{2, 0, 0, 0}, // D0: P1 and P3 are new (P2's last visit was D-3, not D-1)
			{0, 2, 1, 0}, // D1: P1, P3 return; P2 comes back after a gap (last seen D-3)
			{0, 0, 0, 3}, // D2: nobody; all three were active the day before
			{0, 0, 1, 0}, // D3: P1 comes back
		}
		if len(r.Points) != len(want) {
			t.Fatalf("%d points, want %d", len(r.Points), len(want))
		}
		for i, p := range r.Points {
			got := [4]uint64{p.New, p.Returning, p.Resurrected, p.Dormant}
			if got != want[i] {
				t.Errorf("D%d = %v, want %v", i, got, want[i])
			}
		}
		if r.QuickRatio == nil || math.Abs(*r.QuickRatio-4.0/3) > 1e-9 {
			t.Errorf("quick ratio = %v, want 4/3", r.QuickRatio)
		}
		// By week everything lands in one or two weeks; just check it runs and adds up.
		w, err := q.Lifecycle(context.Background(), LifecycleSpec{Events: []string{"app_open"}, Period: "week"}, from, to)
		if err != nil || len(w.Points) == 0 {
			t.Fatalf("weekly: %v, %+v", err, w)
		}
	})
}

func TestIntegrationFrequency(t *testing.T) {
	q, from, to := setupAnalysis(t)
	r, err := q.Frequency(context.Background(), FrequencySpec{Event: "app_open", Measure: "days"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	// P1 on 3 days, P3 on 2, P2 on 1 (its D-3 visit is outside the range).
	got := map[string]uint64{}
	for _, b := range r.Buckets {
		got[b.Label] = b.People
	}
	if r.Days != 4 || len(r.Buckets) != 4 || got["1"] != 1 || got["2"] != 1 || got["3"] != 1 || got["4"] != 0 {
		t.Fatalf("days histogram = %+v (days %d)", r.Buckets, r.Days)
	}
	if r.People != 3 || r.Average != 2 || r.Median != 2 {
		t.Errorf("people %d avg %v median %v, want 3, 2, 2", r.People, r.Average, r.Median)
	}
	ev, err := q.Frequency(context.Background(), FrequencySpec{Measure: "events"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	// Any event, per person: P1 3 app_open + page_view + purchase + video_play = 6; P3 3 (2 app_open, page_view);
	// P2 2 (app_open, Video Play); E1 2, E2 1, E3 2, E4 2, E5 3.
	got = map[string]uint64{}
	for _, b := range ev.Buckets {
		got[b.Label] = b.People
	}
	if got["1"] != 1 || got["2"] != 4 || got["3"] != 2 || got["4"] != 0 || got["6–10"] != 1 {
		t.Errorf("events histogram = %+v", ev.Buckets)
	}
}

func TestIntegrationSessions(t *testing.T) {
	q, from, to := setupAnalysis(t)
	r, err := q.Sessions(context.Background(), SessionsSpec{Granularity: "day"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	s := r.Summary
	// S1, S2, S3, S4, S5, S7 (S6 is before the range); 9 events; lengths 300, 120 and four bounces.
	if s.Sessions != 6 || s.People != 3 || s.AvgSeconds != 70 || s.EventsPerVisit != 1.5 || math.Abs(s.BounceRate-4.0/6) > 1e-9 {
		t.Fatalf("summary = %+v", s)
	}
	if len(r.Points) != 4 || r.Points[0].Sessions != 2 || r.Points[1].Sessions != 3 || r.Points[2].Sessions != 0 || r.Points[3].Sessions != 1 {
		t.Errorf("by day = %+v", r.Points)
	}
	if len(r.Entries) != 1 || r.Entries[0].Name != "app_open" || r.Entries[0].Sessions != 6 {
		t.Errorf("entries = %+v", r.Entries)
	}
	byPath, err := q.Sessions(context.Background(), SessionsSpec{EntryBy: "props.path"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(byPath.Entries) != 2 || byPath.Entries[0] != (SessionsEnd{Name: "/home", Sessions: 5, BounceRate: 0.8}) || byPath.Entries[1].Name != "/blog" {
		t.Errorf("entry pages = %+v", byPath.Entries)
	}
	if len(byPath.Exits) != 2 || byPath.Exits[0].Name != "/home" || byPath.Exits[0].Sessions != 5 || byPath.Exits[1].Name != "/checkout" {
		t.Errorf("exit pages = %+v", byPath.Exits)
	}
	bySource, err := q.Sessions(context.Background(), SessionsSpec{EntryBy: "props.utm_source"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	src := map[string]uint64{}
	for _, e := range bySource.Entries {
		src[e.Name] = e.Sessions
	}
	if src["(none)"] != 4 || src["google"] != 1 || src["twitter"] != 1 {
		t.Errorf("sources = %+v", bySource.Entries)
	}
}

func TestIntegrationLeaderboard(t *testing.T) {
	q, from, to := setupAnalysis(t)
	r, err := q.Trends(context.Background(), TrendsSpec{Series: []Metric{{Event: "app_open"}}, GroupBy: "props.path", Leaderboard: true, Compare: true}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	lb := r.Leaderboard
	if len(lb) != 2 || lb[0].Group != "/home" || lb[0].Value != 5 || lb[0].Events != 5 || lb[0].People != 3 ||
		lb[1].Group != "/blog" || lb[1].Value != 1 || lb[1].People != 1 {
		t.Fatalf("leaderboard = %+v", lb)
	}
	// The previous 4 days hold P2's D-3 visit to /home.
	if lb[0].Prev == nil || *lb[0].Prev != 1 || lb[1].Prev == nil || *lb[1].Prev != 0 {
		t.Errorf("previous period = %+v, %+v", lb[0], lb[1])
	}
}

func TestIntegrationExperiment(t *testing.T) {
	q, from, to := setupAnalysis(t)
	spec := ExperimentSpec{Exposure: "paywall_view", Variant: "props.variant", Conversion: "buy"}
	r, err := q.Experiment(context.Background(), spec, from, to)
	if err != nil {
		t.Fatal(err)
	}
	// B is the control (most people: E3, E4, E5); E3 bought before seeing it. A: E1 bought, E2 didn't.
	if r.Control != "B" || len(r.Variants) != 2 {
		t.Fatalf("result = %+v", r)
	}
	b, a := r.Variants[0], r.Variants[1]
	if b.Variant != "B" || b.Exposed != 3 || b.Converted != 2 || a.Variant != "A" || a.Exposed != 2 || a.Converted != 1 {
		t.Fatalf("variants = %+v", r.Variants)
	}
	if a.Lift == nil || math.Abs(*a.Lift-(0.5/(2.0/3)-1)) > 1e-9 || a.PValue == nil || a.Significant || b.Lift != nil {
		t.Errorf("comparison = lift %v p %v sig %v", a.Lift, a.PValue, a.Significant)
	}
	if !(b.RateLow < b.Rate && b.Rate < b.RateHigh) {
		t.Errorf("interval %v..%v around %v", b.RateLow, b.RateHigh, b.Rate)
	}
	// Within 1 day, E4's purchase (2 days later) no longer counts.
	spec.WindowDays = 1
	spec.Control = "A"
	r, err = q.Experiment(context.Background(), spec, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if r.Control != "A" || r.Variants[0].Variant != "A" || r.Variants[1].Converted != 1 {
		t.Errorf("1-day window, control A = %+v", r.Variants)
	}
}

func TestIntegrationMergedEvents(t *testing.T) {
	q, from, to := setupAnalysis(t)
	count := func() float64 {
		r, err := q.Trends(context.Background(), TrendsSpec{Series: []Metric{{Event: "video_play"}}}, from, to)
		if err != nil {
			t.Fatal(err)
		}
		return r.Series[0].Total
	}
	if n := count(); n != 1 {
		t.Fatalf("before merging: %v, want 1", n)
	}
	q.Merges = map[string]string{"Video Play": "video_play"}
	if n := count(); n != 2 {
		t.Fatalf("after merging: %v, want 2", n)
	}
	// First times follow merges too: P1's first video_play (D0) and P2's first "Video Play" (D1) both count.
	bothFirstTimePaths(t, q, func(t *testing.T) {
		a, err := q.Active(context.Background(), ActiveSpec{Events: []string{"video_play"}}, from, to)
		if err != nil {
			t.Fatal(err)
		}
		if a.Summary.NewUsers != 2 {
			t.Errorf("new video players = %d, want 2", a.Summary.NewUsers)
		}
	})
	// A breakdown by event name shows the merged name only.
	r, err := q.Trends(context.Background(), TrendsSpec{Series: []Metric{{}}, GroupBy: "event_name", Leaderboard: true}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range r.Leaderboard {
		if row.Group == "Video Play" {
			t.Fatal("merged name still shown in a breakdown")
		}
		if row.Group == "video_play" && row.Events != 2 {
			t.Errorf("video_play = %d events, want 2", row.Events)
		}
	}
}
