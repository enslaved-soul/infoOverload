package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/config"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/ingest"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/queue"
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

	consumer, err := queue.NewConsumer(cfg.KafkaBrokers, cfg.KafkaTopic, cfg.KafkaGroup)
	if err != nil {
		log.Fatal(err)
	}
	defer consumer.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Printf("worker consuming topic=%s group=%s brokers=%v", cfg.KafkaTopic, cfg.KafkaGroup, cfg.KafkaBrokers)
	ingest.NewWorker(consumer, conn, cfg.BatchSize, cfg.FlushInterval).Run(ctx)
	log.Print("worker stopped")
}
