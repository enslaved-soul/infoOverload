package queue

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/config"
)

func TestAuthOpts(t *testing.T) {
	if opts, err := AuthOpts(config.Kafka{}); err != nil || len(opts) != 0 {
		t.Errorf("no login: got %d options, %v", len(opts), err)
	}
	for _, m := range []string{"PLAIN", "SCRAM-SHA-256", "SCRAM-SHA-512"} {
		if opts, err := AuthOpts(config.Kafka{SASLMechanism: m, Username: "u", Password: "p", TLS: true}); err != nil || len(opts) != 2 {
			t.Errorf("%s with TLS: got %d options, %v", m, len(opts), err)
		}
	}
	bad := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(bad, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := AuthOpts(config.Kafka{TLS: true, TLSCAFile: bad}); err == nil {
		t.Error("a CA file without certificates should be refused")
	}
	if _, err := AuthOpts(config.Kafka{TLS: true, TLSCAFile: bad + ".missing"}); err == nil {
		t.Error("a missing CA file should be refused")
	}
}
