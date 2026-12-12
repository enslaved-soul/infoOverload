//go:build integration

// Person properties, people lists and profiles, and the funnel's extras (time to convert, exclusions,
// conversion over time, picking out drop-offs) against a real ClickHouse. Needs the dev stack (the ingestor
// creates the person_props materialized view).
//
//	CLICKHOUSE_ADDR=localhost:9001 CLICKHOUSE_PASSWORD=dev go test -tags integration ./internal/query/
package query

import (
	"context"
	"fmt"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

// The people, all starting two days ago at T0:
//
//	A  anonymous x1 views a page (T0), signs up as ua (+10m), identify {plan: pro, seats: 3}, checkout (+30m), purchase (+40m)
//	B  signs up as ub (T0), identify {plan: free}, checkout (+1h), opens a support ticket (+1h10m), purchase (+2h)
//	C  signs up as uc (T0), identify {plan: free, country: IN}, a day later identify {plan: pro}; never checks out
//	D  anonymous x4 only views a page (T0)
type pev struct {
	typ, name, user, anon string
	at                    time.Duration // after T0
	props                 string
}

var funnelPeople = []pev{
	{"page", "page_view", "", "x1", 0, `{}`},
	{"track", "signup", "ua", "x1", 10 * time.Minute, `{}`},
	{"identify", "identify", "ua", "x1", 10*time.Minute + time.Second, `{"plan":"pro","seats":3}`},
	{"track", "checkout", "ua", "x1", 30 * time.Minute, `{}`},
	{"track", "purchase", "ua", "x1", 40 * time.Minute, `{}`},
	{"track", "signup", "ub", "x2", 0, `{}`},
	{"identify", "identify", "ub", "x2", time.Second, `{"plan":"free"}`},
	{"track", "checkout", "ub", "x2", time.Hour, `{}`},
	{"track", "support_ticket", "ub", "x2", 70 * time.Minute, `{}`},
	{"track", "purchase", "ub", "x2", 2 * time.Hour, `{}`},
	{"track", "signup", "uc", "x3", 0, `{}`},
	{"identify", "identify", "uc", "x3", time.Second, `{"plan":"free","country":"IN"}`},
	{"identify", "identify", "uc", "x3", 24 * time.Hour, `{"plan":"pro"}`},
	{"page", "page_view", "", "x4", 0, `{}`},
}

func setupPeople(t *testing.T) (*Q, time.Time, time.Time) {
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
	project := "itp_" + time.Now().Format("150405.000000")
	now := time.Now().UTC()
	t0 := now.Add(-48 * time.Hour).Truncate(time.Minute)
	if t0.Truncate(24*time.Hour) != t0.Add(3*time.Hour).Truncate(24*time.Hour) {
		t0 = t0.Add(-4 * time.Hour) // keep every person's start on the same calendar day
	}
	batch, err := conn.PrepareBatch(context.Background(), "INSERT INTO events (project_id, event_id, event_type, event_name, ts, user_id, anon_id, session_id, platform, app_version, os_version, device_model, props)")
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range funnelPeople {
		if err := batch.Append(project, project+"-"+string(rune('a'+i)), e.typ, e.name, t0.Add(e.at), e.user, e.anon, "s-"+e.anon, "web", "1.0", "", "", e.props); err != nil {
			t.Fatal(err)
		}
	}
	if err := batch.Send(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		for _, tbl := range []string{"events", "identities", "person_props"} {
			_ = conn.Exec(ctx, "ALTER TABLE "+tbl+" DELETE WHERE project_id = ?", project)
		}
	})
	return &Q{Conn: conn, Project: project, Now: now}, now.AddDate(0, 0, -7), now
}

func stepUsers(r *FunnelResult) []uint64 {
	out := make([]uint64, len(r.Steps))
	for i, s := range r.Steps {
		out[i] = s.Users
	}
	return out
}

func eqU(a, b []uint64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestIntegrationFunnelExtras(t *testing.T) {
	q, from, to := setupPeople(t)
	ctx := context.Background()
	spec := FunnelSpec{Steps: []string{"signup", "checkout", "purchase"}, WindowSeconds: 7 * 86400}

	r, err := q.Funnel(ctx, spec, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if got := stepUsers(r); !eqU(got, []uint64{3, 2, 2}) {
		t.Fatalf("steps = %v, want [3 2 2]", got)
	}
	// signup → checkout: A 20 min, B 60 min. checkout → purchase: A 10 min, B 60 min. Whole funnel: A 30 min, B 2 h.
	med := r.Steps[1].MedianSeconds
	if med == nil || *med < 1200 || *med > 3600 || *r.Steps[1].P90Seconds < *med {
		t.Errorf("signup → checkout median %v p90 %v, want within 20–60 min", med, r.Steps[1].P90Seconds)
	}
	if r.Steps[0].MedianSeconds != nil {
		t.Errorf("step 1 has no time to convert")
	}
	if r.MedianSeconds == nil || *r.MedianSeconds < 1800 || *r.MedianSeconds > 7200 {
		t.Errorf("whole-funnel median = %v, want within 30 min – 2 h", r.MedianSeconds)
	}
	var started, converted uint64
	for _, p := range r.OverTime {
		started += p.Started
		converted += p.Converted
		if p.Started > 0 && (p.Started != 3 || p.Converted != 2) {
			t.Errorf("everyone started on one day: got bucket %v started %d converted %d", p.Bucket, p.Started, p.Converted)
		}
	}
	if started != 3 || converted != 2 || r.Granularity != "day" {
		t.Errorf("over time: started %d converted %d (%s), want 3 and 2 by day", started, converted, r.Granularity)
	}

	// B opened a support ticket between starting and finishing.
	ex := spec
	ex.Exclude = []string{"support_ticket"}
	r, err = q.Funnel(ctx, ex, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if got := stepUsers(r); !eqU(got, []uint64{2, 1, 1}) {
		t.Errorf("with exclusion steps = %v, want [2 1 1]", got)
	}

	// Breakdown by a person property uses the latest value: C was upgraded to pro.
	bd := spec
	bd.GroupBy = "user.plan"
	r, err = q.Funnel(ctx, bd, from, to)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]uint64{}
	for _, g := range r.Breakdown {
		got[g.Group] = []uint64{g.Steps[0].Users, g.Steps[2].Users}
	}
	if !eqU(got["pro"], []uint64{2, 1}) || !eqU(got["free"], []uint64{1, 1}) {
		t.Errorf("by user.plan = %v, want pro [2 1] and free [1 1]", got)
	}

	// Who dropped off after step 1 (C), who finished (A, B).
	for _, c := range []struct {
		step int
		mode string
		want []string
	}{{1, "dropped", []string{"uc"}}, {3, "reached", []string{"ua", "ub"}}, {2, "reached", []string{"ua", "ub"}}} {
		res, err := q.People(ctx, PeopleSpec{Funnel: &FunnelSelection{FunnelSpec: spec, Step: c.step, Mode: c.mode}}, from, to)
		if err != nil {
			t.Fatal(err)
		}
		if ids := personIDs(res); !eqS(ids, c.want) {
			t.Errorf("step %d %s = %v, want %v", c.step, c.mode, ids, c.want)
		}
	}
}

func personIDs(r *PeopleResult) []string {
	var ids []string
	for _, p := range r.People {
		ids = append(ids, p.ID)
	}
	sort.Strings(ids)
	return ids
}

func eqS(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestIntegrationPeopleAndPersonProperties(t *testing.T) {
	q, from, to := setupPeople(t)
	ctx := context.Background()

	all, err := q.People(ctx, PeopleSpec{}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	// x1's anonymous page view belongs to ua; x4 was never identified and stays an anonymous person.
	if ids := personIDs(all); !eqS(ids, []string{"ua", "ub", "uc", "x4"}) || all.Total != 4 {
		t.Fatalf("people = %v (total %d), want ua ub uc x4", ids, all.Total)
	}
	for _, p := range all.People {
		if p.ID == "uc" && p.Props["plan"] != "pro" {
			t.Errorf("uc plan = %q, want the latest value pro", p.Props["plan"])
		}
		if p.ID == "uc" && p.Props["country"] != "IN" {
			t.Errorf("uc country = %q, want IN (kept from the first identify)", p.Props["country"])
		}
	}

	for _, c := range []struct {
		spec PeopleSpec
		want []string
	}{
		{PeopleSpec{Search: "pro"}, []string{"ua", "uc"}},                                                         // by property value
		{PeopleSpec{Search: "UB"}, []string{"ub"}},                                                                // by id, any case
		{PeopleSpec{Filters: []Filter{{Field: "user.plan", Op: "eq", Value: "free"}}}, []string{"ub"}},            // person property
		{PeopleSpec{Filters: []Filter{{Field: "user.seats", Op: "gte", Value: "2"}}}, []string{"ua"}},             // numeric
		{PeopleSpec{Filters: []Filter{{Field: "event_name", Op: "eq", Value: "checkout"}}}, []string{"ua", "ub"}}, // did an event
	} {
		res, err := q.People(ctx, c.spec, from, to)
		if err != nil {
			t.Fatal(err)
		}
		if ids := personIDs(res); !eqS(ids, c.want) {
			t.Errorf("%+v = %v, want %v", c.spec, ids, c.want)
		}
	}

	p, err := q.Person(ctx, "ua")
	if err != nil || p == nil {
		t.Fatalf("person ua: %v %v", p, err)
	}
	if p.Events != 5 || !eqS(p.DeviceIDs, []string{"x1"}) || p.Props["plan"] != "pro" || p.Props["seats"] != "3" {
		t.Errorf("ua = %d events, devices %v, props %v; want 5 (incl. the anonymous page view), [x1], plan pro seats 3", p.Events, p.DeviceIDs, p.Props)
	}
	evs, err := q.PersonEvents(ctx, "ua", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 5 || evs[0].Name != "purchase" || evs[4].Name != "page_view" {
		t.Errorf("ua events newest first = %d, first %q last %q", len(evs), evs[0].Name, evs[len(evs)-1].Name)
	}
	if p, err := q.Person(ctx, "nobody"); err != nil || p != nil {
		t.Errorf("unknown person = %v %v, want nil", p, err)
	}

	keys, err := PersonProperties(ctx, q.Conn, q.Project)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 3 || keys[0].Key != "plan" || keys[0].People != 3 {
		t.Errorf("person properties = %+v, want plan (3 people), then country and seats", keys)
	}

	// Trends broken down by a person property, and a cohort on one.
	tr, err := q.Trends(ctx, TrendsSpec{Series: []Metric{{Event: "signup", Measure: "unique_users"}}, GroupBy: "user.plan"}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	byPlan := map[string]float64{}
	for _, s := range tr.Series {
		byPlan[s.Group] = s.Total
	}
	if byPlan["pro"] != 2 || byPlan["free"] != 1 {
		t.Errorf("signups by user.plan = %v, want pro 2 free 1", byPlan)
	}
	for _, c := range []struct {
		def  CohortDef
		want uint64
	}{
		{CohortDef{Conditions: []CohortCondition{{Type: "property", Days: 30, Filters: []Filter{{Field: "user.plan", Op: "eq", Value: "pro"}}}}}, 2},
		{CohortDef{Conditions: []CohortCondition{{Type: "funnel", Days: 30, Steps: []string{"signup", "checkout"}, WindowDays: 7, Step: 1, Mode: "dropped"}}}, 1},
		{CohortDef{Conditions: []CohortCondition{{Type: "did", Event: "signup", Days: 30, Filters: []Filter{{Field: "user.plan", Op: "eq", Value: "free"}}}}}, 1},
	} {
		pv, err := q.PreviewCohort(ctx, c.def)
		if err != nil {
			t.Fatal(err)
		}
		if pv.Size != c.want {
			t.Errorf("cohort %+v = %d people, want %d", c.def.Conditions[0], pv.Size, c.want)
		}
	}
}

func TestIntegrationFlows(t *testing.T) {
	q, from, to := setupPeople(t)
	ctx := context.Background()
	// After signup, in the same session (identify calls are not actions, so they are skipped):
	// A checkout → purchase; B checkout → support_ticket → purchase; C nothing.
	r, err := q.Flows(ctx, FlowsSpec{Event: "signup", Depth: 3, Collapse: true}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	nodes := map[string]FlowNode{}
	for _, n := range r.Nodes {
		nodes[fmt.Sprintf("%d/%s", n.Step, n.Name)] = n
	}
	if r.People != 3 || nodes["0/signup"].Exits != 1 || nodes["1/checkout"].People != 2 || nodes["2/purchase"].People != 1 ||
		nodes["2/purchase"].Exits != 1 || nodes["2/support_ticket"].People != 1 || nodes["3/purchase"].People != 1 {
		t.Errorf("flows after signup = %+v", r.Nodes)
	}
	// Before purchase: B support_ticket ← checkout; A checkout ← signup.
	r, err = q.Flows(ctx, FlowsSpec{Event: "purchase", Direction: "before", Depth: 2}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	nodes = map[string]FlowNode{}
	for _, n := range r.Nodes {
		nodes[fmt.Sprintf("%d/%s", n.Step, n.Name)] = n
	}
	if r.People != 2 || nodes["1/checkout"].People != 1 || nodes["1/support_ticket"].People != 1 || nodes["2/checkout"].People != 1 || nodes["2/signup"].People != 1 {
		t.Errorf("flows before purchase = %+v", r.Nodes)
	}
}
