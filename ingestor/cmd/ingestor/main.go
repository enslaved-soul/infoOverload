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
	"github.com/enslaved-soul/infoOverload/ingestor/internal/store"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}

	publisher, err := queue.NewPublisher(cfg.KafkaBrokers, cfg.KafkaTopic)
	if err != nil {
		log.Fatal(err)
	}
	defer publisher.Close()

	conn, err := store.DBConnect(cfg.ClickHouseAddr, cfg.ClickHouseDB, cfg.ClickHouseUser, cfg.ClickHousePassword)
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	resolver := keys.NewResolver(conn, cfg.WriteKeys)
	initCtx, cancelInit := context.WithTimeout(context.Background(), 15*time.Second)
	if err := resolver.EnsureSchema(initCtx); err != nil {
		log.Fatalf("api_keys schema: %v", err)
	}
	if err := resolver.Refresh(initCtx); err != nil {
		log.Fatalf("load write keys: %v", err)
	}
	cancelInit()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go resolver.Run(ctx)

	mux := http.NewServeMux()
	api.NewHandler(publisher, resolver).Register(mux)
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.CORS(cfg.CORSOrigins, mux),
		ReadHeaderTimeout: 5 * time.Second,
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
