package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/api"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/config"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/ingest"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/store"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}

	conn, err := store.DBConnect(cfg.ClickHouseAddr, cfg.ClickHouseDB, cfg.ClickHouseUser, cfg.ClickHousePassword)
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	if err := store.EnsureSchema(conn); err != nil {
		log.Fatal(err)
	}

	if cfg.WriteKeys == nil {
		log.Print("WARNING: INGESTOR_WRITE_KEYS is not set; accepting any write key and using it as the project id")
	}

	batcher := ingest.NewBatcher(conn, cfg.QueueSize, cfg.BatchSize, cfg.FlushInterval)
	batcherCtx, stopBatcher := context.WithCancel(context.Background())
	go batcher.Run(batcherCtx)

	mux := http.NewServeMux()
	api.NewHandler(batcher, cfg.WriteKeys).Register(mux)
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.CORS(cfg.CORSOrigins, mux),
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("listening on %s", cfg.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	<-ctx.Done()
	log.Print("shutting down: draining in-flight requests")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("http shutdown: %v", err)
	}

	stopBatcher()
	<-batcher.Done()
	log.Print("flushed remaining events")
}
