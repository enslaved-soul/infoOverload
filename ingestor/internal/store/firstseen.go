package store

import (
	"context"
	"fmt"
	"log"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// FirstSeenDDL is shared with the query service (which creates the table too, so either can start first); %s is
// the engine (see Engine).
//
// When each id first did each event: one row per (project, event name, id) once merged, plus a row with an
// empty event name for the first event of any kind. id is the user id, or the anonymous id for events without one (anon = 1);
// reports map anonymous ids to their user through identities, so a person's first time is the earliest of all
// their ids. Retention, new users, lifecycle and "first seen" cohorts read this instead of every event a project
// ever stored. Several rows per key exist until merges combine them, so readers take min(ts).
const FirstSeenDDL = `
	CREATE TABLE IF NOT EXISTS first_seen (
		project_id LowCardinality(String),
		event_name LowCardinality(String),
		anon       UInt8,
		id         String,
		ts         SimpleAggregateFunction(min, DateTime64(3, 'UTC'))
	) ENGINE = %s
	ORDER BY (project_id, event_name, anon, id)`

// FirstSeenSelect turns events into first_seen rows; the materialized view runs it on every inserted block and
// the backfill on stored events. Shared with the query service, which rebuilds rows after deletions.
const FirstSeenSelect = `
	SELECT project_id, name AS event_name, anon, id, min(t) AS ts FROM (
		SELECT project_id, arrayJoin([toString(event_name), '']) AS name, user_id = '' AS anon,
		       if(user_id != '', user_id, anon_id) AS id, ts AS t
		FROM events%s
	) GROUP BY project_id, name, anon, id`

// FirstSeenReady is first_seen's table comment once every stored event is in it. Reports only read the table
// after that; until then they compute first times from events as before.
const FirstSeenReady = "backfilled"

// ensureFirstSeen creates the table and the materialized view that fills it, then backfills events stored
// before the view existed. The backfill is safe to repeat (several workers starting together, or a restart
// part-way): rows only ever lower a minimum. It runs once per project to bound memory, and is marked done with
// the table comment.
func ensureFirstSeen(ctx context.Context, conn driver.Conn, replicated bool) error {
	if err := conn.Exec(ctx, fmt.Sprintf(FirstSeenDDL, Engine("AggregatingMergeTree", replicated))); err != nil {
		return err
	}
	if err := conn.Exec(ctx, `CREATE MATERIALIZED VIEW IF NOT EXISTS first_seen_mv TO first_seen AS `+fmt.Sprintf(FirstSeenSelect, "")); err != nil {
		return err
	}
	var comment string
	if err := conn.QueryRow(ctx, `SELECT comment FROM system.tables WHERE database = currentDatabase() AND name = 'first_seen'`).Scan(&comment); err != nil {
		return err
	}
	if comment == FirstSeenReady {
		return nil
	}
	rows, err := conn.Query(ctx, `SELECT DISTINCT project_id FROM events`)
	if err != nil {
		return err
	}
	var projects []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			return err
		}
		projects = append(projects, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// A big project has many ids: let the GROUP BY spill to disk rather than fail on a small machine.
	settings := ` SETTINGS max_bytes_before_external_group_by = 268435456`
	for _, p := range projects {
		if err := conn.Exec(ctx, `INSERT INTO first_seen `+fmt.Sprintf(FirstSeenSelect, " WHERE project_id = ?")+settings, p); err != nil {
			return fmt.Errorf("first_seen backfill for %s: %w", p, err)
		}
	}
	if err := conn.Exec(ctx, `ALTER TABLE first_seen MODIFY COMMENT '`+FirstSeenReady+`'`); err != nil {
		return err
	}
	log.Printf("first_seen: created materialized view and backfilled %d projects", len(projects))
	return nil
}
