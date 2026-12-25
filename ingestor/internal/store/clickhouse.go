package store

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/config"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
)

// EnsureSchema creates the tables and views the worker writes to. replicated: on a cluster (see DBConnect).
func EnsureSchema(conn driver.Conn, replicated bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS events (
			project_id   LowCardinality(String),
			event_id     String,
			event_type   LowCardinality(String),
			event_name   LowCardinality(String),
			ts           DateTime64(3, 'UTC'),
			user_id      String,
			anon_id      String,
			session_id   String,
			platform     LowCardinality(String),
			app_version  LowCardinality(String),
			os_version   LowCardinality(String),
			device_model LowCardinality(String),
			props        String
		) ENGINE = `+Engine("MergeTree", replicated)+`
		PARTITION BY toYYYYMM(ts)
		ORDER BY (project_id, event_name, ts)
	`); err != nil {
		return err
	}

	// Lets the worker's duplicate check skip granules instead of scanning (see dedup.go).
	// Existing parts are not indexed until `ALTER TABLE events MATERIALIZE INDEX idx_event_id`; dedup is still correct without it, just slower.
	if err := conn.Exec(ctx, `ALTER TABLE events ADD INDEX IF NOT EXISTS idx_event_id event_id TYPE bloom_filter(0.01) GRANULARITY 1`); err != nil {
		return err
	}

	// Accounts (or teams, workspaces…) an event belongs to: group type → key. Added to installs from before groups.
	if err := conn.Exec(ctx, `ALTER TABLE events ADD COLUMN IF NOT EXISTS groups Map(LowCardinality(String), String)`); err != nil {
		return err
	}

	if err := ensureIdentities(ctx, conn, replicated); err != nil {
		return err
	}
	if err := ensurePersonProps(ctx, conn, replicated); err != nil {
		return err
	}
	if err := ensureGroupProps(ctx, conn, replicated); err != nil {
		return err
	}
	// The one-time backfill reads every stored event, which can take a while on a big install.
	fctx, fcancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer fcancel()
	if err := ensureFirstSeen(fctx, conn, replicated); err != nil {
		return err
	}

	// CREATE TABLE IF NOT EXISTS silently keeps a table created with an older schema.
	var n uint64
	if err := conn.QueryRow(ctx, `
		SELECT count() FROM system.columns
		WHERE database = currentDatabase() AND table = 'events' AND name = 'project_id'
	`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return errors.New("events table has an outdated schema (no project_id column); drop it with `DROP TABLE events` and restart")
	}
	return nil
}

func FlushEvents(conn driver.Conn, buffer []event.Event) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	batch, err := conn.PrepareBatch(ctx, "INSERT INTO events (project_id, event_id, event_type, event_name, ts, user_id, anon_id, session_id, platform, app_version, os_version, device_model, props, groups)")
	if err != nil {
		return err
	}
	defer batch.Close()

	for _, ev := range buffer {
		ts := ev.TimeStamp
		if ts.IsZero() {
			ts = time.Now().UTC()
		}

		props := "{}"
		if len(ev.Props) > 0 && string(ev.Props) != "null" {
			props = string(ev.Props)
		}

		if err := batch.Append(
			ev.ProjectID,
			ev.EventID,
			ev.EventType,
			ev.EventName,
			ts,
			ev.UserID,
			ev.AnonID,
			ev.SessionID,
			ev.Context.Platform,
			ev.Context.AppVersion,
			ev.Context.OSVersion,
			ev.Context.DeviceModel,
			props,
			groupsOf(ev),
		); err != nil {
			return err
		}
	}

	return batch.Send()
}

// DBConnect opens the events database. On a cluster (cfg.Cluster set) it first makes sure the database exists on
// every replica as a Replicated database, so tables created later appear on all of them, including replicas
// added afterwards.
func DBConnect(cfg config.ClickHouse) (driver.Conn, error) {
	if cfg.Cluster != "" {
		if err := ensureReplicatedDatabase(cfg); err != nil {
			return nil, err
		}
	}
	conn, err := open(cfg, cfg.Database)
	if err != nil {
		return nil, err
	}
	log.Printf("db connected on %s", strings.Join(cfg.Addrs, ","))
	return conn, nil
}

func open(cfg config.ClickHouse, database string) (driver.Conn, error) {
	opts := &clickhouse.Options{
		// In order: every service uses the first replica that answers, so a worker's duplicate check reads what
		// it (and the other workers) just wrote. The next address takes over while one is down.
		Addr:             cfg.Addrs,
		ConnOpenStrategy: clickhouse.ConnOpenInOrder,
		Auth:             clickhouse.Auth{Database: database, Username: cfg.User, Password: cfg.Password},
		DialTimeout:      5 * time.Second,
	}
	if cfg.Secure {
		opts.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if cfg.Cluster != "" {
		// Schema changes wait for the replicas that are up, not for one that is down (it catches up when it is back).
		opts.Settings = clickhouse.Settings{"distributed_ddl_output_mode": "none_only_active"}
	}
	conn, err := clickhouse.Open(opts)
	if err != nil {
		return nil, err
	}
	if err := conn.Ping(context.Background()); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func ensureReplicatedDatabase(cfg config.ClickHouse) error {
	if !validName(cfg.Database) || !validName(cfg.Cluster) {
		return errors.New("CLICKHOUSE_DB and CLICKHOUSE_CLUSTER may only contain letters, digits and underscores")
	}
	conn, err := open(cfg, "system")
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var engine string
	err = conn.QueryRow(ctx, `SELECT engine FROM system.databases WHERE name = ?`, cfg.Database).Scan(&engine)
	switch {
	case err == nil && engine != "Replicated":
		return fmt.Errorf("CLICKHOUSE_CLUSTER is set but database %q is a %s database; use a new database name (CLICKHOUSE_DB) and it is created as a Replicated one", cfg.Database, engine)
	case err == nil:
		return nil
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	// The path in Keeper is fixed per database name; {shard} and {replica} come from each server's macros.
	return conn.Exec(ctx, fmt.Sprintf(`CREATE DATABASE IF NOT EXISTS %s ON CLUSTER %s ENGINE = Replicated('/infooverload/databases/%s', '{shard}', '{replica}')`,
		cfg.Database, cfg.Cluster, cfg.Database))
}

func validName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// Engine names a table engine, replicated on a cluster: Engine("ReplacingMergeTree(ts)", true) is
// "ReplicatedReplacingMergeTree(ts)". Inside a Replicated database the Keeper path and replica name are implied.
func Engine(base string, replicated bool) string {
	if replicated {
		return "Replicated" + base
	}
	return base
}

func groupsOf(ev event.Event) map[string]string {
	if ev.Groups == nil {
		return map[string]string{}
	}
	return ev.Groups
}
