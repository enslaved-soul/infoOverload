package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr               string
	ClickHouseAddr     string
	ClickHouseDB       string
	ClickHouseUser     string
	ClickHousePassword string
	// PostgresURL is where write keys live (managed in the dashboard); the ingest API reads them every 10 s.
	PostgresURL string
	// WriteKeys maps write key to project id. Nil when INGESTOR_WRITE_KEYS is unset (dev mode).
	WriteKeys     map[string]string
	CORSOrigins   []string
	BatchSize     int
	FlushInterval time.Duration
	// MaxEventAge: events whose time_stamp is older than this are dropped at ingest (INGEST_MAX_EVENT_AGE).
	MaxEventAge  time.Duration
	KafkaBrokers []string
	KafkaTopic   string
	KafkaGroup   string
}

func Load() (Config, error) {
	cfg := Config{
		Addr:               getenv("INGESTOR_ADDR", ":8082"),
		ClickHouseAddr:     getenv("CLICKHOUSE_ADDR", "localhost:9001"),
		ClickHouseDB:       getenv("CLICKHOUSE_DB", "default"),
		ClickHouseUser:     getenv("CLICKHOUSE_USER", "default"),
		ClickHousePassword: getenv("CLICKHOUSE_PASSWORD", "dev"),
		PostgresURL:        getenv("POSTGRES_URL", "postgres://infooverload:dev@localhost:5433/infooverload?sslmode=disable"),
		CORSOrigins:        splitList(getenv("INGESTOR_CORS_ORIGINS", "*")),
		KafkaBrokers:       splitList(getenv("KAFKA_BROKERS", "localhost:19092")),
		KafkaTopic:         getenv("KAFKA_TOPIC", "events"),
		KafkaGroup:         getenv("KAFKA_GROUP", "clickhouse-writers"),
	}

	var err error
	if cfg.WriteKeys, err = parseWriteKeys(os.Getenv("INGESTOR_WRITE_KEYS")); err != nil {
		return Config{}, err
	}
	if cfg.BatchSize, err = getint("INGESTOR_BATCH_SIZE", 1000); err != nil {
		return Config{}, err
	}
	if cfg.FlushInterval, err = time.ParseDuration(getenv("INGESTOR_FLUSH_INTERVAL", "5s")); err != nil {
		return Config{}, fmt.Errorf("INGESTOR_FLUSH_INTERVAL: %w", err)
	}
	if cfg.MaxEventAge, err = time.ParseDuration(getenv("INGEST_MAX_EVENT_AGE", "720h")); err != nil || cfg.MaxEventAge <= 0 {
		return Config{}, fmt.Errorf("INGEST_MAX_EVENT_AGE: want a positive duration like 720h")
	}
	if len(cfg.KafkaBrokers) == 0 {
		return Config{}, fmt.Errorf("KAFKA_BROKERS must not be empty")
	}
	return cfg, nil
}

// parseWriteKeys parses "key1:project1,key2:project2".
func parseWriteKeys(s string) (map[string]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	keys := make(map[string]string)
	for _, pair := range splitList(s) {
		key, project, ok := strings.Cut(pair, ":")
		if !ok || key == "" || project == "" {
			return nil, fmt.Errorf("INGESTOR_WRITE_KEYS: invalid entry %q, expected key:project_id", pair)
		}
		keys[key] = project
	}
	return keys, nil
}

func getenv(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func getint(name string, fallback int) (int, error) {
	v := os.Getenv(name)
	if v == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%s: must be a positive integer, got %q", name, v)
	}
	return n, nil
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}
