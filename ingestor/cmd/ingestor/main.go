package main

import (
	"fmt"
	"log"
	"net/http"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/api"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/ingest"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/store"
)

func main() {
	port := 8082
	addr := fmt.Sprintf(":%d", port)
	dbPort := 9001
	dbAddr := fmt.Sprintf("localhost:%d", dbPort)
	mux := http.NewServeMux()
	conn, err := store.DBConnect(dbAddr)
	if err := store.EnsureSchema(conn); err != nil {
		log.Fatal(err)
	}
	if err != nil { log.Fatal(err) }
	defer conn.Close()
	mux.HandleFunc("POST /v1/event", api.HandleEvents)
	go ingest.ConsumeEvents(conn)
	log.Printf("listening on %s", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatal(err)
	}
}
