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

func consumeEvents() {
	buffer := make([]Event, 0, 1000)
	ticker := time.NewTicker(5 * time.Second) // to remember, will put this in env file so user can balance between cost and level of staleness
	defer ticker.Stop()
	for {
		select {
		case ev := <-ch:
			buffer = append(buffer, ev)
			if len(buffer) >= 1000 {
				flushEvents(buffer)
				buffer = buffer[:0]
			}
		case <-ticker.C:
			if len(buffer) > 0 {
				flushEvents(buffer)
				fmt.Print("FLushed using ticker")
				buffer = buffer[:0]
			}
		}

	}
}

func flushEvents(buffer []Event) {
	length := len(buffer)
	fmt.Print(length)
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
	if err != nil { log.Fatal(err) }
	defer conn.Close()
	mux.HandleFunc("POST /v1/event", handleEvents)
	go consumeEvents()
	log.Printf("listening on %s", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatal(err)
	}
}
