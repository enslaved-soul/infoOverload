//go:build integration

package api

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/store"
)

// Digest headlines against real ClickHouse: 3 signups in the last 7 days against 2 the 7 days before.
//
//	CLICKHOUSE_ADDR=localhost:9001 CLICKHOUSE_PASSWORD=dev go test -tags integration ./internal/api/ -run Digest
func TestIntegrationDigestHeadlines(t *testing.T) {
	addr := os.Getenv("CLICKHOUSE_ADDR")
	if addr == "" {
		addr = "localhost:9001"
	}
	pw := os.Getenv("CLICKHOUSE_PASSWORD")
	if pw == "" {
		pw = "dev"
	}
	conn, err := store.Connect(addr, "default", "default", pw)
	if err != nil {
		t.Skipf("no ClickHouse at %s: %v", addr, err)
	}
	ctx := context.Background()
	project := "itd_" + time.Now().Format("150405.000000")
	b, err := conn.PrepareBatch(ctx, "INSERT INTO events (project_id, event_id, event_type, event_name, ts, user_id, anon_id, session_id, platform, app_version, os_version, device_model, props)")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i, daysAgo := range []int{1, 2, 3, 9, 10} {
		if err := b.Append(project, project+string(rune('a'+i)), "track", "signup", now.AddDate(0, 0, -daysAgo), "u"+string(rune('a'+i)), "", "", "web", "", "", "", "{}"); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Send(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Exec(context.Background(), "ALTER TABLE events DELETE WHERE project_id = ?", project) })

	h := &Handler{conn: conn}
	q := h.NewQ(ctx, project)
	card := func(report string) string {
		got, rng := h.digestHeadline(ctx, q, dashItem{ID: "c", Title: "t", Report: json.RawMessage(report)})
		return got + " | " + rng
	}
	if got := card(`{"type":"trends","range":"7d","trends":{"series":[{"event":"signup","measure":"total"}],"granularity":"day"}}`); got != "signup 3 (▲ 50%) | last 7 days" {
		t.Errorf("trends headline = %q", got)
	}
	if got := card(`{"type":"funnel","range":"30d","funnel":{"steps":["signup","buy"],"window_days":7}}`); got != "0.0% converted (5 → 0) | last 30 days" {
		t.Errorf("funnel headline = %q", got)
	}
	if got := card(`{"type":"flows","range":"7d","flows":{"event":"signup"}}`); !strings.HasPrefix(got, "open the dashboard") {
		t.Errorf("flows headline = %q", got)
	}
	if got := card(`{"type":"trends","range":"nonsense"}`); !strings.HasPrefix(got, "invalid time range") {
		t.Errorf("bad range headline = %q", got)
	}
}
