package store

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
)

func EnsureSchema(conn driver.Conn) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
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
		) ENGINE = MergeTree
		PARTITION BY toDate(ts)
		ORDER BY (project_id, event_name, ts)
	`); err != nil {
		return err
	}

	// Lets the worker's duplicate check skip granules instead of scanning (see dedup.go).
	// Existing parts are not indexed until `ALTER TABLE events MATERIALIZE INDEX idx_event_id`; dedup is still correct without it, just slower.
	if err := conn.Exec(ctx, `ALTER TABLE events ADD INDEX IF NOT EXISTS idx_event_id event_id TYPE bloom_filter(0.01) GRANULARITY 1`); err != nil {
		return err
	}

	if err := ensureIdentities(ctx, conn); err != nil {
		return err
	}
	if err := ensurePersonProps(ctx, conn); err != nil {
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

	batch, err := conn.PrepareBatch(ctx, "INSERT INTO events (project_id, event_id, event_type, event_name, ts, user_id, anon_id, session_id, platform, app_version, os_version, device_model, props)")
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
		); err != nil {
			return err
		}
	}

	return batch.Send()
}

func DBConnect(addr, database, username, password string) (driver.Conn, error) {
	conn, err := clickhouse.Open(&clickhouse.Options{
		Addr:        []string{addr},
		Auth:        clickhouse.Auth{Database: database, Username: username, Password: password},
		DialTimeout: 5 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	if err := conn.Ping(context.Background()); err != nil {
		return nil, err
	}
	log.Printf("db connected on %s", addr)
	return conn, nil
}
