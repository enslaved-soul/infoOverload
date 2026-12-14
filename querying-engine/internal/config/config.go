package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/mail"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/store"
)

type Config struct {
	Addr       string
	ClickHouse store.Options
	// ReadKeys maps read key → project id. Nil when QUERY_READ_KEYS is unset (dev mode).
	ReadKeys    map[string]string
	CORSOrigins []string
	// PostgresURL is the app database (users, projects, keys, dashboards, cohorts).
	PostgresURL string
	// AdminPassword is the setup code that unlocks creating the first owner account. With AdminEmail also set,
	// that owner is created automatically on first start (for unattended installs).
	AdminPassword string
	AdminEmail    string
	// AdminSecret signs the demo's read-only tokens (derived from AdminPassword when empty).
	AdminSecret string
	// CookieSecure: "" = Secure flag on HTTPS only, "1" = always, "0" = never.
	CookieSecure string
	// DemoProject, when set, enables the public read-only demo ("View live demo" on the login page) for that project id.
	DemoProject string
	// QueryMaxMemory caps ClickHouse memory per report query, in bytes (QUERY_MAX_MEMORY; 0 = the default, 1 GiB).
	QueryMaxMemory int64
	// AppURL is the dashboard's address, linked from alert messages (APP_URL).
	AppURL string
	// AlertsAllowPrivate lets alert webhooks use plain HTTP and internal addresses (ALERT_WEBHOOK_ALLOW_PRIVATE=1).
	AlertsAllowPrivate bool
	// SecretsKey encrypts stored AI API keys (SECRETS_KEY; ADMIN_SECRET when empty).
	SecretsKey string
	// AIAllowPrivate lets AI connections use endpoints on private networks, e.g. a local Ollama
	// (AI_ALLOW_PRIVATE_ENDPOINTS=1).
	AIAllowPrivate bool
	// Mail is the SMTP server for invites, password resets, alerts and digests (SMTP_*); empty host = no email.
	Mail mail.Config
}

func Load() (Config, error) {
	cfg := Config{
		Addr: getenv("QUERY_ADDR", ":8083"),
		ClickHouse: store.Options{
			Addrs:    splitList(getenv("CLICKHOUSE_ADDR", "localhost:9001")),
			Database: getenv("CLICKHOUSE_DB", "default"),
			User:     getenv("CLICKHOUSE_USER", "default"),
			Password: getenv("CLICKHOUSE_PASSWORD", "dev"),
			Secure:   os.Getenv("CLICKHOUSE_SECURE") == "1",
			Cluster:  strings.TrimSpace(os.Getenv("CLICKHOUSE_CLUSTER")),
		},
		CORSOrigins:        splitList(getenv("QUERY_CORS_ORIGINS", "*")),
		PostgresURL:        getenv("POSTGRES_URL", "postgres://infooverload:dev@localhost:5433/infooverload?sslmode=disable"),
		AdminPassword:      os.Getenv("ADMIN_PASSWORD"),
		AdminEmail:         strings.TrimSpace(os.Getenv("ADMIN_EMAIL")),
		CookieSecure:       strings.TrimSpace(os.Getenv("COOKIE_SECURE")),
		AdminSecret:        os.Getenv("ADMIN_SECRET"),
		DemoProject:        strings.TrimSpace(os.Getenv("DEMO_PROJECT_ID")),
		AppURL:             strings.TrimRight(strings.TrimSpace(os.Getenv("APP_URL")), "/"),
		AlertsAllowPrivate: os.Getenv("ALERT_WEBHOOK_ALLOW_PRIVATE") == "1",
		SecretsKey:         os.Getenv("SECRETS_KEY"),
		AIAllowPrivate:     os.Getenv("AI_ALLOW_PRIVATE_ENDPOINTS") == "1",
		Mail: mail.Config{
			Host:     strings.TrimSpace(os.Getenv("SMTP_HOST")),
			Username: os.Getenv("SMTP_USERNAME"),
			Password: os.Getenv("SMTP_PASSWORD"),
			From:     strings.TrimSpace(os.Getenv("SMTP_FROM")),
			TLS:      strings.ToLower(getenv("SMTP_TLS", "starttls")),
		},
	}
	cfg.Mail.Port = 587
	if cfg.Mail.TLS == "tls" {
		cfg.Mail.Port = 465
	}
	if v := strings.TrimSpace(os.Getenv("SMTP_PORT")); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil {
			return Config{}, fmt.Errorf("SMTP_PORT: %v", err)
		}
		cfg.Mail.Port = p
	}
	if err := cfg.Mail.Validate(); err != nil {
		return Config{}, err
	}
	if cfg.Mail.Enabled() && cfg.AppURL == "" {
		return Config{}, fmt.Errorf("emails link to the dashboard: set APP_URL (e.g. https://app.example.com) when SMTP_HOST is set")
	}
	if len(cfg.ClickHouse.Addrs) == 0 {
		return Config{}, fmt.Errorf("CLICKHOUSE_ADDR must not be empty")
	}
	var err error
	if cfg.ReadKeys, err = parseKeys(os.Getenv("QUERY_READ_KEYS")); err != nil {
		return Config{}, err
	}
	if v := strings.TrimSpace(os.Getenv("QUERY_MAX_MEMORY")); v != "" {
		if cfg.QueryMaxMemory, err = strconv.ParseInt(v, 10, 64); err != nil || cfg.QueryMaxMemory < 64<<20 {
			return Config{}, fmt.Errorf("QUERY_MAX_MEMORY: want bytes, at least 67108864 (64 MiB)")
		}
	}
	return cfg, nil
}

func parseKeys(s string) (map[string]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	keys := make(map[string]string)
	for _, pair := range splitList(s) {
		key, project, ok := strings.Cut(pair, ":")
		if !ok || key == "" || project == "" {
			return nil, fmt.Errorf("QUERY_READ_KEYS: invalid entry %q, expected key:project_id", pair)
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

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}
