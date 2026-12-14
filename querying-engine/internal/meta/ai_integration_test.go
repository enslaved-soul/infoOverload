//go:build integration

package meta

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestIntegrationAIConnections(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	str := func(v string) *string { return &v }
	yes := true

	// No secret: keys can't be stored.
	if _, err := s.CreateAIConnection(ctx, "ai_x", "", AIConnectionInput{Name: str("x"), Provider: str("anthropic"), Model: str("m"), Key: str("sk-ant-api03-abcdefghij1234")}); !errors.Is(err, ErrNoSecret) {
		t.Fatalf("without a secret: %v", err)
	}
	s.WithSecret("first secret")

	key := "sk-ant-api03-abcdefghijklmnopqrstuvwxyz-9f3c"
	a, err := s.CreateAIConnection(ctx, "ai_a", "", AIConnectionInput{Name: str("Claude"), Provider: str("anthropic"), Model: str("claude-opus-5-5"), Key: &key})
	if err != nil {
		t.Fatal(err)
	}
	if !a.IsDefault || !a.HasKey || a.KeyHint != "sk-ant-…9f3c" || !a.ShareResults {
		t.Fatalf("created = %+v", a)
	}
	// The ciphertext is not the key.
	var raw []byte
	if err := s.db.QueryRow(ctx, `SELECT key_ciphertext FROM ai_connections WHERE id = 'ai_a'`).Scan(&raw); err != nil || strings.Contains(string(raw), "abcdefghij") {
		t.Fatalf("stored key is readable: %v", err)
	}
	if got, err := s.AIKey(a); err != nil || got != key {
		t.Fatalf("decrypted %q, %v", got, err)
	}

	// A second connection that asks to be the default takes over; the first stops being it.
	b, err := s.CreateAIConnection(ctx, "ai_b", "", AIConnectionInput{Name: str("Local"), Provider: str("openai"), Model: str("llama3"),
		BaseURL: str("http://ollama:11434/v1"), IsDefault: &yes})
	if err != nil || !b.IsDefault || b.HasKey {
		t.Fatalf("second = %+v, %v", b, err)
	}
	if def, _ := s.AIConnection(ctx, ""); def.ID != "ai_b" {
		t.Errorf("default = %s", def.ID)
	}
	if a2, _ := s.AIConnection(ctx, "ai_a"); a2.IsDefault {
		t.Error("two defaults")
	}

	// Updating without a key keeps it; an empty key removes it.
	if a2, err := s.UpdateAIConnection(ctx, "ai_a", AIConnectionInput{Model: str("claude-sonnet-5-5"), IsDefault: &yes}); err != nil || !a2.HasKey || a2.Model != "claude-sonnet-5-5" || !a2.IsDefault {
		t.Fatalf("update = %+v, %v", a2, err)
	}
	if b2, _ := s.AIConnection(ctx, "ai_b"); b2.IsDefault {
		t.Error("default not moved back")
	}

	// Usage shows up on the connection and counts toward the rate limit.
	for i := 0; i < 3; i++ {
		if err := s.RecordAIUsage(ctx, AIUsage{ConnectionID: "ai_a", InputTokens: 1000, OutputTokens: 100, ToolCalls: 2, OK: true}); err != nil {
			t.Fatal(err)
		}
	}
	if a3, _ := s.AIConnection(ctx, "ai_a"); a3.Questions != 3 || a3.InputTokens != 3000 || a3.OutputTokens != 300 {
		t.Errorf("usage = %d questions, %d in, %d out", a3.Questions, a3.InputTokens, a3.OutputTokens)
	}
	if n, err := s.AIQuestionsSince(ctx, "nobody", time.Now().Add(-time.Hour)); err != nil || n != 0 {
		t.Errorf("questions = %d, %v", n, err)
	}

	// A different server secret can't read the key: the connection says so instead of sending garbage.
	s.WithSecret("another secret")
	a4, _ := s.AIConnection(ctx, "ai_a")
	if _, err := s.AIKey(a4); !errors.Is(err, ErrKeyUnreadable) {
		t.Errorf("wrong secret: %v", err)
	}

	// Deleting the default makes the remaining connection the default.
	if err := s.DeleteAIConnection(ctx, "ai_a"); err != nil {
		t.Fatal(err)
	}
	if def, err := s.AIConnection(ctx, ""); err != nil || def.ID != "ai_b" || !def.IsDefault {
		t.Errorf("after delete: %+v, %v", def, err)
	}
	if err := s.DeleteAIConnection(ctx, "ai_a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}
}

func TestKeyHint(t *testing.T) {
	for key, want := range map[string]string{
		"sk-ant-api03-abcdefghijklmnopqrstuvwxyz-9f3c": "sk-ant-…9f3c",
		"sk-proj-abcdefghijklmnopqrstuvwxyz1234":       "sk-proj…1234",
		"short":                                        "…rt",
	} {
		if got := KeyHint(key); got != want {
			t.Errorf("KeyHint(%q) = %q, want %q", key, got, want)
		}
	}
}
