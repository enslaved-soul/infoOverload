//go:build integration

package mail

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// Sends through a real SMTP server and reads the message back. Mailpit is enough:
//
//	docker run -d -p 127.0.0.1:1025:1025 -p 127.0.0.1:8025:8025 axllent/mailpit:v1.27
//	go test -tags integration ./internal/mail/
func TestIntegrationSend(t *testing.T) {
	api := os.Getenv("MAILPIT_API")
	if api == "" {
		api = "http://localhost:8025"
	}
	if _, err := http.Get(api + "/api/v1/messages"); err != nil {
		t.Skipf("no Mailpit at %s: %v", api, err)
	}
	subject := "infoOverload test " + time.Now().Format(time.RFC3339Nano)
	c := Config{Host: "localhost", Port: 1025, From: "infoOverload <analytics@example.com>", TLS: "none"}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := Send(ctx, c, Message{To: "ada@example.com", Subject: subject, Text: "Hello Ada", HTML: "<p>Hello <b>Ada</b></p>"}); err != nil {
		t.Fatal(err)
	}
	// STARTTLS required but not offered: a clear error, not a silent plaintext send.
	c.TLS = "starttls"
	if err := Send(ctx, c, Message{To: "ada@example.com", Subject: "x", Text: "x"}); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("starttls against a server without it: %v", err)
	}
	resp, err := http.Get(api + "/api/v1/messages?limit=50")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var found struct {
		Messages []struct {
			Subject string
			To      []struct{ Address string }
			From    struct{ Address string }
		} `json:"messages"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&found); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, m := range found.Messages {
		if m.Subject == subject {
			n++
			if m.To[0].Address != "ada@example.com" || m.From.Address != "analytics@example.com" {
				t.Errorf("message = %+v", m)
			}
		}
	}
	if n != 1 {
		t.Fatalf("found %d messages titled %q", n, subject)
	}
}
