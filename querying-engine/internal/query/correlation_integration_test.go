//go:build integration

package query

import (
	"context"
	"fmt"
	"math"
	"os"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
)

// 40 people view pricing, then 20 of them watch a demo. 16 of the 20 watchers sign up, and 4 of the 20 others
// do. Everyone saw a landing page before pricing (outside the funnel), and the converters do "after_signup"
// after converting: neither may count. Half carry source=ads on the pricing event, unrelated to signing up.
func TestIntegrationFunnelCorrelation(t *testing.T) {
	addr, pw := os.Getenv("CLICKHOUSE_ADDR"), os.Getenv("CLICKHOUSE_PASSWORD")
	if addr == "" {
		addr = "localhost:9001"
	}
	if pw == "" {
		pw = "dev"
	}
	conn, err := clickhouse.Open(&clickhouse.Options{Addr: []string{addr}, Auth: clickhouse.Auth{Database: "default", Username: "default", Password: pw}})
	if err != nil || conn.Ping(context.Background()) != nil {
		t.Skipf("no ClickHouse at %s", addr)
	}
	ctx := context.Background()
	project := "itc_" + time.Now().Format("150405.000000")
	d0 := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -5)
	b, err := conn.PrepareBatch(ctx, "INSERT INTO events (project_id, event_id, event_type, event_name, ts, user_id, anon_id, session_id, platform, app_version, os_version, device_model, props)")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	add := func(user, name string, at time.Duration, props string) {
		n++
		if err := b.Append(project, fmt.Sprintf("%s-%d", project, n), "track", name, d0.Add(at), user, "a-"+user, "", "web", "1.0", "", "", props); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 40; i++ {
		u := fmt.Sprintf("u%d", i)
		src := "organic"
		if i%2 == 0 {
			src = "ads"
		}
		add(u, "landing", time.Hour, `{}`)
		add(u, "pricing", 2*time.Hour, fmt.Sprintf(`{"source":%q}`, src))
		if i < 20 {
			add(u, "watched_demo", 3*time.Hour, `{}`)
		}
		if i < 16 || (i >= 20 && i < 24) {
			add(u, "signup", 4*time.Hour, `{}`)
			add(u, "after_signup", 5*time.Hour, `{}`)
		}
	}
	if err := b.Send(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Exec(context.Background(), "ALTER TABLE events DELETE WHERE project_id = ?", project) })

	q := &Q{Conn: conn, Project: project}
	r, err := q.FunnelCorrelation(ctx, CorrelationSpec{Funnel: FunnelSpec{Steps: []string{"pricing", "signup"}, WindowSeconds: 86400}}, d0, d0.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	if r.Reached != 40 || r.Converted != 20 {
		t.Fatalf("reached %d, converted %d; want 40, 20", r.Reached, r.Converted)
	}
	if len(r.Events) != 1 {
		t.Fatalf("events = %+v, want only watched_demo", r.Events)
	}
	e := r.Events[0]
	if e.Event != "watched_demo" || e.People != 20 || e.Converted != 16 || e.RateWith != 0.8 || e.RateWithout != 0.2 || math.Abs(e.Ratio-4) > 1e-9 || !e.Significant {
		t.Errorf("watched_demo = %+v", e)
	}
	for _, p := range r.Properties {
		if p.Property == "platform" {
			t.Errorf("platform is the same for everyone, so it can't tell anything: %+v", p)
		}
		if p.Property == "source" && (p.People != 20 || p.Converted != 10 || math.Abs(p.Ratio-1) > 1e-9 || p.Significant) {
			t.Errorf("source = %+v, want 20 people, 10 converted, ratio 1, not significant", p)
		}
	}
	if len(r.Properties) != 2 {
		t.Errorf("properties = %+v, want source=ads and source=organic", r.Properties)
	}
	if _, err := q.FunnelCorrelation(ctx, CorrelationSpec{Funnel: FunnelSpec{Steps: []string{"pricing", "signup"}}, From: 2, To: 2}, d0, d0.AddDate(0, 0, 1)); err == nil {
		t.Error("From = To should be refused")
	}
}
