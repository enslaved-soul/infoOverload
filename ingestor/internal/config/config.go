package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Addr       string
	ClickHouse ClickHouse
	// PostgresURL is where write keys live (managed in the dashboard); the ingest API reads them every 10 s.
	PostgresURL string
	// WriteKeys maps write key to project id. Nil when INGESTOR_WRITE_KEYS is unset (dev mode).
	WriteKeys     map[string]string
	CORSOrigins   []string
	BatchSize     int
	FlushInterval time.Duration
	// MaxEventAge: events whose time_stamp is older than this are dropped at ingest (INGEST_MAX_EVENT_AGE).
	MaxEventAge  time.Duration
	Kafka        Kafka
	KafkaBrokers []string
	KafkaTopic   string
	KafkaGroup   string
}

// ClickHouse is where events are stored. One address on a single machine; on a cluster, list every replica
// (the first one that answers is used, the others take over when it is down) and name the cluster.
type ClickHouse struct {
	Addrs    []string // CLICKHOUSE_ADDR, comma-separated host:port (native protocol)
	Database string   // CLICKHOUSE_DB
	User     string   // CLICKHOUSE_USER
	Password string   // CLICKHOUSE_PASSWORD
	Secure   bool     // CLICKHOUSE_SECURE=1: TLS (hosted ClickHouse, usually port 9440)
	// Cluster (CLICKHOUSE_CLUSTER) is the cluster's name in the servers' remote_servers config. When set, the
	// database is created on every replica as a Replicated database and tables use replicated engines.
	Cluster string
}

// Kafka holds the optional login for hosted Kafka/Redpanda.
type Kafka struct {
	SASLMechanism string // KAFKA_SASL_MECHANISM: PLAIN, SCRAM-SHA-256 or SCRAM-SHA-512; empty = no login
	Username      string // KAFKA_USERNAME
	Password      string // KAFKA_PASSWORD
	TLS           bool   // KAFKA_TLS=1
	TLSCAFile     string // KAFKA_TLS_CA_FILE: a CA bundle for brokers with a private certificate
}

func Load() (Config, error) {
	cfg := Config{
		Addr: getenv("INGESTOR_ADDR", ":8082"),
		ClickHouse: ClickHouse{
			Addrs:    splitList(getenv("CLICKHOUSE_ADDR", "localhost:9001")),
			Database: getenv("CLICKHOUSE_DB", "default"),
			User:     getenv("CLICKHOUSE_USER", "default"),
			Password: getenv("CLICKHOUSE_PASSWORD", "dev"),
			Secure:   os.Getenv("CLICKHOUSE_SECURE") == "1",
			Cluster:  strings.TrimSpace(os.Getenv("CLICKHOUSE_CLUSTER")),
		},
		PostgresURL:  getenv("POSTGRES_URL", "postgres://infooverload:dev@localhost:5433/infooverload?sslmode=disable"),
		CORSOrigins:  splitList(getenv("INGESTOR_CORS_ORIGINS", "*")),
		KafkaBrokers: splitList(getenv("KAFKA_BROKERS", "localhost:19092")),
		KafkaTopic:   getenv("KAFKA_TOPIC", "events"),
		KafkaGroup:   getenv("KAFKA_GROUP", "clickhouse-writers"),
		Kafka: Kafka{
			SASLMechanism: strings.ToUpper(strings.TrimSpace(os.Getenv("KAFKA_SASL_MECHANISM"))),
			Username:      os.Getenv("KAFKA_USERNAME"),
			Password:      os.Getenv("KAFKA_PASSWORD"),
			TLS:           os.Getenv("KAFKA_TLS") == "1",
			TLSCAFile:     strings.TrimSpace(os.Getenv("KAFKA_TLS_CA_FILE")),
		},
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
	if len(cfg.ClickHouse.Addrs) == 0 {
		return Config{}, fmt.Errorf("CLICKHOUSE_ADDR must not be empty")
	}
	switch cfg.Kafka.SASLMechanism {
	case "":
	case "PLAIN", "SCRAM-SHA-256", "SCRAM-SHA-512":
		if cfg.Kafka.Username == "" || cfg.Kafka.Password == "" {
			return Config{}, fmt.Errorf("KAFKA_SASL_MECHANISM needs KAFKA_USERNAME and KAFKA_PASSWORD")
		}
	default:
		return Config{}, fmt.Errorf("KAFKA_SASL_MECHANISM: want PLAIN, SCRAM-SHA-256 or SCRAM-SHA-512, got %q", cfg.Kafka.SASLMechanism)
	}
	if cfg.Kafka.TLSCAFile != "" {
		cfg.Kafka.TLS = true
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
