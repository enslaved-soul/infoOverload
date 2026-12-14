package config

import "testing"

func TestClusterAndKafkaLogin(t *testing.T) {
	t.Setenv("CLICKHOUSE_ADDR", "ch-1:9000, ch-2:9000")
	t.Setenv("CLICKHOUSE_CLUSTER", "main")
	t.Setenv("CLICKHOUSE_SECURE", "1")
	t.Setenv("KAFKA_SASL_MECHANISM", "scram-sha-512")
	t.Setenv("KAFKA_USERNAME", "app")
	t.Setenv("KAFKA_PASSWORD", "pw")
	t.Setenv("KAFKA_TLS_CA_FILE", "/ca.pem")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.ClickHouse.Addrs; len(got) != 2 || got[0] != "ch-1:9000" || got[1] != "ch-2:9000" {
		t.Errorf("addrs = %q", got)
	}
	if !cfg.ClickHouse.Secure || cfg.ClickHouse.Cluster != "main" {
		t.Errorf("clickhouse = %+v", cfg.ClickHouse)
	}
	if cfg.Kafka.SASLMechanism != "SCRAM-SHA-512" || !cfg.Kafka.TLS {
		t.Errorf("kafka = %+v (a CA file implies TLS)", cfg.Kafka)
	}
}

func TestKafkaLoginNeedsCredentials(t *testing.T) {
	for _, tc := range []struct{ mech, user, pass string }{
		{"PLAIN", "", "pw"},
		{"SCRAM-SHA-256", "app", ""},
		{"GSSAPI", "app", "pw"},
	} {
		t.Setenv("KAFKA_SASL_MECHANISM", tc.mech)
		t.Setenv("KAFKA_USERNAME", tc.user)
		t.Setenv("KAFKA_PASSWORD", tc.pass)
		if _, err := Load(); err == nil {
			t.Errorf("%+v: want an error", tc)
		}
	}
}

func TestSingleServerDefaults(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.ClickHouse.Addrs) != 1 || cfg.ClickHouse.Cluster != "" || cfg.Kafka.SASLMechanism != "" || cfg.Kafka.TLS {
		t.Errorf("defaults changed: %+v %+v", cfg.ClickHouse, cfg.Kafka)
	}
}
