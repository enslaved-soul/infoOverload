//go:build integration

// Bulk deletion against real ClickHouse (with the ingestor's materialized views in place, as in production):
//
//	CLICKHOUSE_ADDR=localhost:9001 CLICKHOUSE_PASSWORD=dev go test -tags integration ./internal/meta/ -run Deletion
package meta

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

func TestIntegrationDataDeletion(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	chAddr, chPW := os.Getenv("CLICKHOUSE_ADDR"), os.Getenv("CLICKHOUSE_PASSWORD")
	if chAddr == "" {
		chAddr = "localhost:9001"
	}
	if chPW == "" {
		chPW = "dev"
	}
	ch, err := clickhouse.Open(&clickhouse.Options{Addr: []string{chAddr}, Auth: clickhouse.Auth{Database: "default", Username: "default", Password: chPW}})
	if err != nil || ch.Ping(ctx) != nil {
		t.Skipf("no ClickHouse at %s", chAddr)
	}
	var views uint64
	if err := ch.QueryRow(ctx, `SELECT count() FROM system.tables WHERE database = currentDatabase() AND name IN ('identities_mv', 'person_props_mv', 'first_seen_mv')`).Scan(&views); err != nil || views != 3 {
		t.Skip("the ingestor's materialized views are not set up in this ClickHouse")
	}
	s.ch = ch
	p, err := s.CreateProject(ctx, "Deletion test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.EraseEvents(context.Background(), p.ID, DataScope{}) })

	d1 := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	d2, d3 := d1.AddDate(0, 0, 10), d1.AddDate(0, 0, 20)
	type ev struct {
		typ, name         string
		ts                time.Time
		user, anon, props string
	}
	evs := []ev{
		{"identify", "identify", d1, "u1", "a1", `{"plan":"free"}`},
		{"page", "page_view", d1, "u1", "a1", "{}"},
		{"identify", "identify", d2, "u1", "a1", `{"plan":"pro"}`},
		{"page", "page_view", d2, "u1", "a1", "{}"},
		{"track", "signup", d2, "u1", "a1", "{}"},
		{"page", "page_view", d3, "u1", "a1", "{}"},
		{"page", "page_view", d1, "", "a2", "{}"},
		{"identify", "identify", d2, "u2", "a2", "{}"},
		{"page", "page_view", d3, "u2", "a2", "{}"},
		{"page", "page_view", d2, "", "a3", "{}"},
		{"page", "page_view", d2, "u4", "a4", "{}"}, // a4's only link to u4
	}
	b, err := ch.PrepareBatch(ctx, "INSERT INTO events (project_id, event_id, event_type, event_name, ts, user_id, anon_id, session_id, platform, app_version, os_version, device_model, props)")
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range evs {
		if err := b.Append(p.ID, p.ID+string(rune('a'+i)), e.typ, e.name, e.ts, e.user, e.anon, "", "web", "", "", "", e.props); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Send(); err != nil {
		t.Fatal(err)
	}

	count := func(sql string, args ...any) uint64 {
		t.Helper()
		var n uint64
		if err := ch.QueryRow(ctx, sql, append([]any{p.ID}, args...)...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	events := func() uint64 { return count(`SELECT count() FROM events WHERE project_id = ?`) }
	linked := func(anon string) uint64 {
		return count(`SELECT count() FROM identities FINAL WHERE project_id = ? AND anon_id = ?`, anon)
	}
	plan := func() string {
		t.Helper()
		var v string
		if err := ch.QueryRow(ctx, `SELECT argMax(value, ts) FROM person_props WHERE project_id = ? AND person = 'u1' AND key = 'plan'`, p.ID).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	day := func(t time.Time) (*time.Time, *time.Time) {
		from, to := t.Truncate(24*time.Hour), t.Truncate(24*time.Hour).Add(24*time.Hour)
		return &from, &to
	}
	// Collapse every person's and device's older versions, as background merges eventually do: the rebuild must
	// not rely on them.
	for _, tbl := range []string{"identities", "person_props", "first_seen"} {
		if err := ch.Exec(ctx, "OPTIMIZE TABLE "+tbl+" FINAL"); err != nil {
			t.Fatal(err)
		}
	}
	if n := count(`SELECT count() FROM person_props WHERE project_id = ? AND person = 'u1'`); n != 1 {
		t.Fatalf("u1 has %d property rows after OPTIMIZE, want 1", n)
	}
	if events() != 11 || linked("a4") != 1 || plan() != "pro" {
		t.Fatalf("setup: %d events, a4 linked %d, plan %q", events(), linked("a4"), plan())
	}
	// first times per (event, id): "" is any event. A zero time: no row.
	type ft struct {
		event, id string
		want      time.Time
	}
	checkFirst := func(step string, cases ...ft) {
		t.Helper()
		for _, c := range cases {
			var n uint64
			var got time.Time
			if err := ch.QueryRow(ctx, `SELECT count(), min(ts) FROM first_seen WHERE project_id = ? AND event_name = ? AND id = ?`, p.ID, c.event, c.id).Scan(&n, &got); err != nil {
				t.Fatal(err)
			}
			if n == 0 {
				got = time.Time{}
			}
			if !got.Equal(c.want) {
				t.Errorf("%s: first %q of %s = %v, want %v", step, c.event, c.id, got, c.want)
			}
		}
	}
	none := time.Time{}
	checkFirst("setup", ft{"", "u1", d1}, ft{"page_view", "u1", d1}, ft{"signup", "u1", d2}, ft{"", "a2", d1}, ft{"", "u2", d2},
		ft{"page_view", "u2", d3}, ft{"", "a3", d2}, ft{"", "u4", d2})

	// 1. page_view on day 2: u1's, a3's and a4's. Person properties are untouched; a4 loses its only link.
	from, to := day(d2)
	sc := DataScope{From: from, To: to, Events: []string{"page_view"}}
	pv, err := s.PreviewDeletion(ctx, p.ID, sc)
	if err != nil {
		t.Fatal(err)
	}
	if pv.Events != 3 || pv.People != 3 {
		t.Errorf("preview = %d events, %d people; want 3, 3", pv.Events, pv.People)
	}
	if err := s.EraseEvents(ctx, p.ID, sc); err != nil {
		t.Fatal(err)
	}
	if n := events(); n != 8 {
		t.Errorf("after deleting day-2 page views: %d events, want 8", n)
	}
	if linked("a4") != 0 || linked("a1") != 1 || linked("a2") != 1 {
		t.Errorf("links: a4 %d (want 0), a1 %d, a2 %d (want 1)", linked("a4"), linked("a1"), linked("a2"))
	}
	if v := plan(); v != "pro" {
		t.Errorf("plan = %q, want pro (identify events were not deleted)", v)
	}
	checkFirst("day-2 page views", ft{"page_view", "u1", d1}, ft{"", "u1", d1}, ft{"", "a3", none}, ft{"", "u4", none}, ft{"page_view", "u4", none})

	// 2. Day 2's identify events: u1's later identify goes, so their plan is the earlier one again (rebuilt from
	// day 1, whose row was merged away). a2 stays linked through its day-3 event.
	if err := s.EraseEvents(ctx, p.ID, DataScope{From: from, To: to, Events: []string{"identify"}}); err != nil {
		t.Fatal(err)
	}
	if n := events(); n != 6 {
		t.Errorf("after deleting day-2 identifies: %d events, want 6", n)
	}
	if v := plan(); v != "free" {
		t.Errorf("plan = %q, want free", v)
	}
	// u2's identify was their first event; their next is the day-3 page view.
	checkFirst("day-2 identifies", ft{"identify", "u1", d1}, ft{"identify", "u2", none}, ft{"", "u2", d3}, ft{"signup", "u1", d2})

	// 3. The rest of day 2 (signup).
	if err := s.EraseEvents(ctx, p.ID, DataScope{From: from, To: to}); err != nil {
		t.Fatal(err)
	}
	if n := events(); n != 5 {
		t.Errorf("after deleting day 2: %d events, want 5", n)
	}
	if v := plan(); v != "free" {
		t.Errorf("plan = %q, want free", v)
	}
	if linked("a2") != 1 || linked("a1") != 1 {
		t.Errorf("links after day 2: a1 %d, a2 %d; want 1, 1", linked("a1"), linked("a2"))
	}
	checkFirst("day 2", ft{"signup", "u1", none}, ft{"", "u1", d1}, ft{"", "u2", d3})

	// 4. Everything: the project is empty, with no links or properties left.
	if err := s.EraseEvents(ctx, p.ID, DataScope{}); err != nil {
		t.Fatal(err)
	}
	if n, l, pp := events(), count(`SELECT count() FROM identities WHERE project_id = ?`), count(`SELECT count() FROM person_props WHERE project_id = ?`); n+l+pp != 0 {
		t.Errorf("after deleting everything: %d events, %d links, %d properties", n, l, pp)
	}
	if n := count(`SELECT count() FROM first_seen WHERE project_id = ?`); n != 0 {
		t.Errorf("after deleting everything: %d first times", n)
	}

	// Records: one running deletion per project.
	first, err := s.CreateDeletion(ctx, DataDeletion{ID: "del_1", ProjectID: p.ID, Events: []string{"x"}, Requester: "a@b.c"}, "")
	if err != nil || first.Status != "running" {
		t.Fatalf("create: %+v, %v", first, err)
	}
	if _, err := s.CreateDeletion(ctx, DataDeletion{ID: "del_2", ProjectID: p.ID}, ""); !errors.Is(err, ErrBusy) {
		t.Errorf("second running deletion: %v, want ErrBusy", err)
	}
	if err := s.FinishDeletion(ctx, "del_1", errors.New("boom")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateDeletion(ctx, DataDeletion{ID: "del_2", ProjectID: p.ID}, ""); err != nil {
		t.Errorf("after the first finished: %v", err)
	}
	ds, err := s.DataDeletions(ctx, p.ID, 10)
	if err != nil || len(ds) != 2 || ds[1].Status != "failed" || ds[1].Error != "boom" || ds[0].Status != "running" {
		t.Errorf("list = %+v, %v", ds, err)
	}
}
