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
	"github.com/enslaved-soul/infoOverload/ingestor/internal/queue"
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

	if cfg.WriteKeys == nil {
		log.Print("WARNING: INGESTOR_WRITE_KEYS is not set; accepting any write key and using it as the project id")
	}

	mux := http.NewServeMux()
	api.NewHandler(publisher, cfg.WriteKeys).Register(mux)
	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.CORS(cfg.CORSOrigins, mux),
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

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
