package store

import (
	"context"
	"log"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// IdentitiesDDL is shared with the query service (which creates it too, so either can start first).
// One row per (project, anonymous id): the user it was last identified as. ReplacingMergeTree(ts) keeps the
// latest mapping; readers still use argMax(user_id, ts) because merges are eventual.
const IdentitiesDDL = `
	CREATE TABLE IF NOT EXISTS identities (
		project_id LowCardinality(String),
		anon_id    String,
		user_id    String,
		ts         DateTime64(3, 'UTC')
	) ENGINE = ReplacingMergeTree(ts)
	ORDER BY (project_id, anon_id)`

// ensureIdentities sets up identity stitching: whenever an event carries both an anonymous id and a user id
// (every event after identify()), the materialized view records that the anonymous id belongs to that user.
// Queries then attribute the same device's earlier anonymous events to the user, so one person counts once.
func ensureIdentities(ctx context.Context, conn driver.Conn) error {
	if err := conn.Exec(ctx, IdentitiesDDL); err != nil {
		return err
	}
	var hadView uint64
	if err := conn.QueryRow(ctx, `SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = 'identities_mv'`).Scan(&hadView); err != nil {
		return err
	}
	if err := conn.Exec(ctx, `
		CREATE MATERIALIZED VIEW IF NOT EXISTS identities_mv TO identities AS
		SELECT project_id, anon_id, user_id, ts FROM events
		WHERE user_id != '' AND anon_id != ''`); err != nil {
		return err
	}
	if hadView > 0 {
		return nil
	}
	// First start with the view: backfill from events that were stored before it existed.
	// Safe to run twice (two replicas starting together): duplicate rows collapse in the ReplacingMergeTree.
	if err := conn.Exec(ctx, `
		INSERT INTO identities
		SELECT project_id, anon_id, argMax(user_id, ts), max(ts) FROM events
		WHERE user_id != '' AND anon_id != ''
		GROUP BY project_id, anon_id`); err != nil {
		return err
	}
	log.Print("identities: created materialized view and backfilled existing events")
	return nil
}
