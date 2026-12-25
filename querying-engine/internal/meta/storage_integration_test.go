//go:build integration

// Event storage against real ClickHouse (with the worker's materialized views in place, as in production):
//
//	CLICKHOUSE_ADDR=localhost:9001 CLICKHOUSE_PASSWORD=dev go test -tags integration ./internal/meta/ -run 'FirstSeen|Partition'
package meta

import (
	"context"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

func testClickHouse(t *testing.T, database string) driver.Conn {
	t.Helper()
	addr, pw := os.Getenv("CLICKHOUSE_ADDR"), os.Getenv("CLICKHOUSE_PASSWORD")
	if addr == "" {
		addr = "localhost:9001"
	}
	if pw == "" {
		pw = "dev"
	}
	ch, err := clickhouse.Open(&clickhouse.Options{Addr: []string{addr}, Auth: clickhouse.Auth{Database: database, Username: "default", Password: pw}})
	if err != nil || ch.Ping(context.Background()) != nil {
		t.Skipf("no ClickHouse at %s", addr)
	}
	return ch
}

// Deleting a person removes their first times, and redoes those of someone else who used one of their devices.
func TestIntegrationDeletePersonFirstSeen(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	ch := testClickHouse(t, "default")
	var views uint64
	if err := ch.QueryRow(ctx, `SELECT count() FROM system.tables WHERE database = currentDatabase() AND name IN ('identities_mv', 'first_seen_mv')`).Scan(&views); err != nil || views != 2 {
		t.Skip("the worker's materialized views are not set up in this ClickHouse")
	}
	s.ch = ch
	p, err := s.CreateProject(ctx, "Person deletion test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.EraseEvents(context.Background(), p.ID, DataScope{}) })

	d1 := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	d2, d3 := d1.AddDate(0, 0, 1), d1.AddDate(0, 0, 2)
	evs := []struct {
		ts         time.Time
		user, anon string
	}{
		{d1, "", "a1"},                  // anonymous, later identified as u1
		{d2, "u1", "a1"},                // u1 on device a1
		{d1.Add(time.Hour), "u5", "a1"}, // u5 signed in on u1's device once, before u1 did
		{d3, "u5", "a5"},                // and uses their own device later
		{d2, "u6", "a6"},                // someone unrelated
	}
	b, err := ch.PrepareBatch(ctx, "INSERT INTO events (project_id, event_id, event_type, event_name, ts, user_id, anon_id, session_id, platform, app_version, os_version, device_model, props)")
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range evs {
		if err := b.Append(p.ID, fmt.Sprintf("%s-%d", p.ID, i), "track", "app_opened", e.ts, e.user, e.anon, "", "web", "", "", "", "{}"); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Send(); err != nil {
		t.Fatal(err)
	}
	first := func(id string) time.Time {
		t.Helper()
		var n uint64
		var ts time.Time
		if err := ch.QueryRow(ctx, `SELECT count(), min(ts) FROM first_seen WHERE project_id = ? AND event_name = '' AND id = ?`, p.ID, id).Scan(&n, &ts); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return time.Time{}
		}
		return ts
	}
	if !first("u5").Equal(d1.Add(time.Hour)) || !first("a1").Equal(d1) || !first("u1").Equal(d2) {
		t.Fatalf("setup: u5 %v, a1 %v, u1 %v", first("u5"), first("a1"), first("u1"))
	}
	if _, err := s.DeletePerson(ctx, p.ID, "u1"); err != nil {
		t.Fatal(err)
	}
	if !first("u1").IsZero() || !first("a1").IsZero() {
		t.Errorf("u1's first times remain: u1 %v, a1 %v", first("u1"), first("a1"))
	}
	// u5's event on a1 went with u1's device; their first time is now on their own device.
	if got := first("u5"); !got.Equal(d3) {
		t.Errorf("u5 first seen %v, want %v", got, d3)
	}
	if got := first("u6"); !got.Equal(d2) {
		t.Errorf("u6 first seen %v, want %v (untouched)", got, d2)
	}
	// No one else used the deleted person's devices: the list of others is empty.
	if _, err := s.DeletePerson(ctx, p.ID, "u6"); err != nil {
		t.Fatal(err)
	}
	if !first("u6").IsZero() {
		t.Errorf("u6 first seen %v after deletion", first("u6"))
	}
}

// A day-partitioned events table moves to monthly partitions while events keep arriving: none are lost or
// doubled, and materialized views keep receiving inserts.
func TestIntegrationEventPartitionMigration(t *testing.T) {
	ctx := context.Background()
	admin := testClickHouse(t, "default")
	const db = "it_partitions"
	if err := admin.Exec(ctx, `DROP DATABASE IF EXISTS `+db+` SYNC`); err != nil {
		t.Fatal(err)
	}
	if err := admin.Exec(ctx, `CREATE DATABASE `+db); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(context.Background(), `DROP DATABASE IF EXISTS `+db+` SYNC`) })
	ch := testClickHouse(t, db)
	for _, q := range []string{
		`CREATE TABLE events (
			project_id LowCardinality(String), event_id String, event_type LowCardinality(String),
			event_name LowCardinality(String), ts DateTime64(3, 'UTC'), user_id String, anon_id String,
			session_id String, platform LowCardinality(String), app_version LowCardinality(String),
			os_version LowCardinality(String), device_model LowCardinality(String), props String,
			groups Map(LowCardinality(String), String),
			INDEX idx_event_id event_id TYPE bloom_filter(0.01) GRANULARITY 1
		) ENGINE = MergeTree PARTITION BY toDate(ts) ORDER BY (project_id, event_name, ts)`,
		`CREATE TABLE seen (event_id String) ENGINE = MergeTree ORDER BY event_id`,
		`CREATE MATERIALIZED VIEW seen_mv TO seen AS SELECT event_id FROM events`,
	} {
		if err := ch.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	var n atomic.Int64
	insert := func(count int) error {
		b, err := ch.PrepareBatch(ctx, "INSERT INTO events (project_id, event_id, event_type, event_name, ts, user_id, anon_id, session_id, platform, app_version, os_version, device_model, props)")
		if err != nil {
			return err
		}
		base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		for range count {
			i := n.Add(1)
			ts := base.Add(time.Duration(i%90) * 24 * time.Hour) // spread over 90 days
			if err := b.Append("p", fmt.Sprintf("e%d", i), "track", "x", ts, "u", "a", "", "web", "", "", "", "{}"); err != nil {
				return err
			}
		}
		return b.Send()
	}
	for range 20 {
		if err := insert(500); err != nil {
			t.Fatal(err)
		}
	}

	saved := lateInsertWaits
	lateInsertWaits = []time.Duration{2 * time.Second, 2 * time.Second}
	t.Cleanup(func() { lateInsertWaits = saved })

	// A worker keeps inserting small batches throughout.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var insertErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
			if err := insert(7); err != nil {
				insertErr = err
				return
			}
		}
	}()
	s := &Store{ch: ch}
	err := s.MigrateEventPartitions(ctx)
	close(stop)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if insertErr != nil {
		t.Fatal(insertErr)
	}

	var key string
	var tables, rows, ids uint64
	if err := ch.QueryRow(ctx, `SELECT partition_key FROM system.tables WHERE database = currentDatabase() AND name = 'events'`).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if key != monthlyPartitions {
		t.Errorf("partition key %q, want %q", key, monthlyPartitions)
	}
	if err := ch.QueryRow(ctx, `SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = '`+migratingTable+`'`).Scan(&tables); err != nil || tables != 0 {
		t.Errorf("old table left behind (%d, %v)", tables, err)
	}
	if err := ch.QueryRow(ctx, `SELECT count(), uniqExact(event_id) FROM events`).Scan(&rows, &ids); err != nil {
		t.Fatal(err)
	}
	if int64(rows) != n.Load() || rows != ids {
		t.Errorf("%d rows, %d distinct, after inserting %d", rows, ids, n.Load())
	}
	// Inserts after the swap still reach the view.
	before := n.Load()
	if err := insert(3); err != nil {
		t.Fatal(err)
	}
	var viewed uint64
	if err := ch.QueryRow(ctx, `SELECT count() FROM seen WHERE event_id IN (?, ?, ?)`,
		fmt.Sprintf("e%d", before+1), fmt.Sprintf("e%d", before+2), fmt.Sprintf("e%d", before+3)).Scan(&viewed); err != nil || viewed != 3 {
		t.Errorf("view saw %d of 3 new events (%v)", viewed, err)
	}
	// Running it again changes nothing.
	if err := s.MigrateEventPartitions(ctx); err != nil {
		t.Fatal(err)
	}
}
