package store

import (
	"context"
	"fmt"
	"log"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// IdentitiesDDL is shared with the query service (which creates it too, so either can start first); %s is the
// engine (see Engine).
// One row per (project, anonymous id): the user it was last identified as. ReplacingMergeTree(ts) keeps the
// latest mapping; readers still use argMax(user_id, ts) because merges are eventual.
const IdentitiesDDL = `
	CREATE TABLE IF NOT EXISTS identities (
		project_id LowCardinality(String),
		anon_id    String,
		user_id    String,
		ts         DateTime64(3, 'UTC')
	) ENGINE = %s
	ORDER BY (project_id, anon_id)`

// ensureIdentities sets up identity stitching: whenever an event carries both an anonymous id and a user id
// (every event after identify()), the materialized view records that the anonymous id belongs to that user.
// Queries then attribute the same device's earlier anonymous events to the user, so one person counts once.
func ensureIdentities(ctx context.Context, conn driver.Conn, replicated bool) error {
	if err := conn.Exec(ctx, fmt.Sprintf(IdentitiesDDL, Engine("ReplacingMergeTree(ts)", replicated))); err != nil {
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

// PersonPropsDDL is shared with the query service. One row per (project, person, key): the latest value a person
// was given with identify(userId, traits) or setUserProperties(props). The SDK integrator chooses the keys
// (plan, company, country, ...); nothing is predefined. Values are stored as text: strings as is, other JSON
// values as their JSON text ("3", "true").
const PersonPropsDDL = `
	CREATE TABLE IF NOT EXISTS person_props (
		project_id LowCardinality(String),
		person     String,
		key        String,
		value      String,
		ts         DateTime64(3, 'UTC')
	) ENGINE = %s
	ORDER BY (project_id, person, key)`

// personPropsSelect turns identify events into person_props rows. The person is the user id, or the anonymous id
// for properties set before sign-in. A null value clears the property.
const personPropsSelect = `
	SELECT project_id, if(user_id != '', user_id, anon_id) AS person, kv.1 AS key,
	       multiIf(kv.2 = 'null', '', JSONType(kv.2) = 'String', JSONExtractString(kv.2), kv.2) AS value, ts
	FROM events ARRAY JOIN JSONExtractKeysAndValuesRaw(props) AS kv
	WHERE event_type = 'identify' AND (user_id != '' OR anon_id != '') AND length(kv.1) <= 64`

func ensurePersonProps(ctx context.Context, conn driver.Conn, replicated bool) error {
	if err := conn.Exec(ctx, fmt.Sprintf(PersonPropsDDL, Engine("ReplacingMergeTree(ts)", replicated))); err != nil {
		return err
	}
	var hadView uint64
	if err := conn.QueryRow(ctx, `SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = 'person_props_mv'`).Scan(&hadView); err != nil {
		return err
	}
	if err := conn.Exec(ctx, `CREATE MATERIALIZED VIEW IF NOT EXISTS person_props_mv TO person_props AS`+personPropsSelect); err != nil {
		return err
	}
	if hadView > 0 {
		return nil
	}
	// First start with the view: backfill from identify events stored before it existed (idempotent, see above).
	if err := conn.Exec(ctx, `INSERT INTO person_props`+personPropsSelect); err != nil {
		return err
	}
	log.Print("person_props: created materialized view and backfilled existing identify events")
	return nil
}

// GroupPropsDDL is shared with the query service. One row per (project, group type, group key, property): the
// latest value a group was given with the SDKs' group(type, key, traits). %s is the engine.
const GroupPropsDDL = `
	CREATE TABLE IF NOT EXISTS group_props (
		project_id LowCardinality(String),
		group_type LowCardinality(String),
		group_key  String,
		key        String,
		value      String,
		ts         DateTime64(3, 'UTC')
	) ENGINE = %s
	ORDER BY (project_id, group_type, group_key, key)`

// groupPropsSelect turns group events (one group each, its traits in props) into group_props rows. A null value
// clears the property.
const groupPropsSelect = `
	SELECT project_id, mapKeys(groups)[1] AS group_type, mapValues(groups)[1] AS group_key, kv.1 AS key,
	       multiIf(kv.2 = 'null', '', JSONType(kv.2) = 'String', JSONExtractString(kv.2), kv.2) AS value, ts
	FROM events ARRAY JOIN JSONExtractKeysAndValuesRaw(props) AS kv
	WHERE event_type = 'group' AND length(groups) = 1 AND length(kv.1) <= 64`

func ensureGroupProps(ctx context.Context, conn driver.Conn, replicated bool) error {
	if err := conn.Exec(ctx, fmt.Sprintf(GroupPropsDDL, Engine("ReplacingMergeTree(ts)", replicated))); err != nil {
		return err
	}
	var hadView uint64
	if err := conn.QueryRow(ctx, `SELECT count() FROM system.tables WHERE database = currentDatabase() AND name = 'group_props_mv'`).Scan(&hadView); err != nil {
		return err
	}
	if err := conn.Exec(ctx, `CREATE MATERIALIZED VIEW IF NOT EXISTS group_props_mv TO group_props AS`+groupPropsSelect); err != nil {
		return err
	}
	if hadView > 0 {
		return nil
	}
	if err := conn.Exec(ctx, `INSERT INTO group_props`+groupPropsSelect); err != nil {
		return err
	}
	log.Print("group_props: created materialized view and backfilled existing group events")
	return nil
}
