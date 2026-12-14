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
	"github.com/enslaved-soul/infoOverload/ingestor/internal/keys"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/queue"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}

	auth, err := queue.AuthOpts(cfg.Kafka)
	if err != nil {
		log.Fatal(err)
	}
	publisher, err := queue.NewPublisher(cfg.KafkaBrokers, cfg.KafkaTopic, auth...)
	if err != nil {
		log.Fatal(err)
	}
	defer publisher.Close()

	// Write keys live in Postgres. The pool connects lazily, so a database that is still starting (or briefly
	// down) never stops ingestion with static keys; dashboard keys load as soon as it answers.
	db, err := pgxpool.New(context.Background(), cfg.PostgresURL)
	if err != nil {
		log.Fatalf("POSTGRES_URL: %v", err)
	}
	defer db.Close()

	resolver := keys.NewResolver(db, cfg.WriteKeys)
	for attempt := 1; ; attempt++ {
		initCtx, cancelInit := context.WithTimeout(context.Background(), 5*time.Second)
		err := resolver.Refresh(initCtx)
		cancelInit()
		if err == nil {
			break
		}
		if attempt == 15 {
			log.Printf("write keys not loaded yet (%v); starting anyway and retrying every 10s", err)
			break
		}
		log.Printf("waiting for write keys: %v", err)
		time.Sleep(2 * time.Second)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go resolver.Run(ctx)

	mux := http.NewServeMux()
	api.NewHandler(publisher, resolver, cfg.MaxEventAge).Register(mux)
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.CORS(cfg.CORSOrigins, mux),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("ingest-api listening on %s (topic=%s brokers=%v)", cfg.Addr, cfg.KafkaTopic, cfg.KafkaBrokers)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	<-ctx.Done()
	log.Print("shutting down ingest-api")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("http shutdown: %v", err)
	}
}
