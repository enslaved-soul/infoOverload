package config

import (
	"fmt"
	"os"
	"strings"
)

type Config struct {
	Addr               string
	ClickHouseAddr     string
	ClickHouseDB       string
	ClickHouseUser     string
	ClickHousePassword string
	// ReadKeys maps read key → project id. Nil when QUERY_READ_KEYS is unset (dev mode).
	ReadKeys    map[string]string
	CORSOrigins []string
	// AdminPassword protects the dashboard login. AdminSecret optionally overrides the token signing secret.
	AdminPassword string
	AdminSecret   string
	// DemoProject, when set, enables the public read-only demo ("View live demo" on the login page) for that project id.
	DemoProject string
}

func Load() (Config, error) {
	cfg := Config{
		Addr:               getenv("QUERY_ADDR", ":8083"),
		ClickHouseAddr:     getenv("CLICKHOUSE_ADDR", "localhost:9001"),
		ClickHouseDB:       getenv("CLICKHOUSE_DB", "default"),
		ClickHouseUser:     getenv("CLICKHOUSE_USER", "default"),
		ClickHousePassword: getenv("CLICKHOUSE_PASSWORD", "dev"),
		CORSOrigins:        splitList(getenv("QUERY_CORS_ORIGINS", "*")),
		AdminPassword:      os.Getenv("ADMIN_PASSWORD"),
		AdminSecret:        os.Getenv("ADMIN_SECRET"),
		DemoProject:        strings.TrimSpace(os.Getenv("DEMO_PROJECT_ID")),
	}
	var err error
	if cfg.ReadKeys, err = parseKeys(os.Getenv("QUERY_READ_KEYS")); err != nil {
		return Config{}, err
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
