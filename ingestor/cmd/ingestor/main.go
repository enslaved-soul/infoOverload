package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"time"
	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"context"
)

type Context struct {
	Platform    string `json:"platform"`
	AppVersion  string `json:"app_version"`
	OSVersion   string `json:"os_version"`
	DeviceModel string `json:"device_model"`
}

type Event struct {
	EventID   string          `json:"event_id"`
	EventType string          `json:"event_type"`
	EventName string          `json:"event_name"`
	TimeStamp time.Time       `json:"time_stamp"`
	UserID    string          `json:"user_id"`
	AnonID    string          `json:"anon_id"`
	SessionID string          `json:"session_id"`
	Props     json.RawMessage `json:"props"`
}

var ch = make(chan Event, 1000)

func ensureSchema(conn driver.Conn) error {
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

func handleEvents(w http.ResponseWriter, r *http.Request) {
	var ev Event
	if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
		fmt.Print("not nice")
		http.Error(w, "Wrong body", http.StatusBadRequest)
		return
	}

	select {
	case ch <- ev:
		fmt.Print("nice")
		w.WriteHeader(http.StatusAccepted)
		return
	default:
		fmt.Print("not nice")
		http.Error(w, "overloaded", http.StatusTooManyRequests)
		return
	}
}

func consumeEvents(conn driver.Conn) {
	buffer := make([]Event, 0, 1000)
	ticker := time.NewTicker(5 * time.Second) // to remember, will put this in env file so user can balance between cost and level of staleness
	defer ticker.Stop()
	for {
		select {
		case ev := <-ch:
			buffer = append(buffer, ev)
			if len(buffer) >= 1000 {
				flushEvents(conn, buffer)
				buffer = buffer[:0]
			}
		case <-ticker.C:
			if len(buffer) > 0 {
				flushEvents(conn, buffer)
				fmt.Print("FLushed using ticker")
				buffer = buffer[:0]
			}
		}

	}
}

func flushEvents(conn driver.Conn, buffer []Event) error {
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

func dbConnect(addr string) (driver.Conn, error) {
    conn, err := clickhouse.Open(&clickhouse.Options{
        Addr: []string{addr},
        Auth: clickhouse.Auth{Database: "default", Username: "default", Password: "dev"},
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


func main() {
	port := 8082
	addr := fmt.Sprintf(":%d", port)
	dbPort := 9001
	dbAddr := fmt.Sprintf("localhost:%d", dbPort)
	mux := http.NewServeMux()
	conn, err := dbConnect(dbAddr)
	if err := ensureSchema(conn); err != nil {
		log.Fatal(err)
	}
	if err != nil { log.Fatal(err) }
	defer conn.Close()
	mux.HandleFunc("POST /v1/event", handleEvents)
	go consumeEvents(conn)
	log.Printf("listening on %s", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatal(err)
	}
}
