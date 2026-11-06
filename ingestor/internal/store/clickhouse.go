package store

import (
	"context"
	"log"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
)

func EnsureSchema(conn driver.Conn) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS events (
			event_id    String,
			event_type  LowCardinality(String),
			event_name  LowCardinality(String),
			ts          DateTime64(3, 'UTC'),
			user_id     String,
			anon_id     String,
			session_id  String,
			props       String
		) ENGINE = MergeTree
		PARTITION BY toDate(ts)
		ORDER BY (event_name, ts)
	`)
}

func FlushEvents(conn driver.Conn, buffer []event.Event) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	batch, err := conn.PrepareBatch(ctx, "INSERT INTO events (event_id, event_type, event_name, ts, user_id, anon_id, session_id, props)")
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
		if len(ev.Props) > 0 {
			props = string(ev.Props)
		}

		if err := batch.Append(
			ev.EventID,
			ev.EventType,
			ev.EventName,
			ts,
			ev.UserID,
			ev.AnonID,
			ev.SessionID,
			props,
		); err != nil {
			return err
		}
	}

	return batch.Send()
}

func DBConnect(addr string) (driver.Conn, error) {
	conn, err := clickhouse.Open(&clickhouse.Options{
		Addr:        []string{addr},
		Auth:        clickhouse.Auth{Database: "default", Username: "default", Password: "dev"},
		DialTimeout: 5 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	if err := conn.Ping(context.Background()); err != nil {
		return nil, err
	}
	log.Printf("db connected on on %s", addr)
	return conn, nil
}
