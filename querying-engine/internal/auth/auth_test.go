package auth

import (
	"strings"
	"testing"
	"time"
)

func TestPasswordHashRoundTrip(t *testing.T) {
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("hash format = %q", h)
	}
	if !CheckPassword(h, "correct horse battery") {
		t.Fatal("right password rejected")
	}
	if CheckPassword(h, "correct horse batterz") || CheckPassword(h, "") {
		t.Fatal("wrong password accepted")
	}
	h2, _ := HashPassword("correct horse battery")
	if h == h2 {
		t.Fatal("two hashes of one password should differ (random salt)")
	}
	for _, bad := range []string{"", "plain", "$argon2id$v=19$m=0,t=2,p=1$AAAA$AAAA", "$bcrypt$x$y$z$w", "$argon2id$v=19$m=99999999,t=2,p=1$AAAA$AAAA"} {
		if CheckPassword(bad, "x") {
			t.Fatalf("malformed hash %q accepted", bad)
		}
	}
}

func TestPasswordPolicy(t *testing.T) {
	if CheckPasswordPolicy("short") == nil {
		t.Error("a 5-character password should be refused")
	}
	if CheckPasswordPolicy("ten chars!") != nil {
		t.Error("10 characters should be enough")
	}
	if CheckPasswordPolicy(strings.Repeat("x", 300)) == nil {
		t.Error("absurdly long passwords should be refused")
	}
}

func TestTokensAreRandomAndStoredHashed(t *testing.T) {
	a, ha, _ := NewToken()
	b, hb, _ := NewToken()
	if a == b || ha == hb || len(a) < 40 {
		t.Fatalf("tokens %q %q", a, b)
	}
	if HashToken(a) != ha || ha == a {
		t.Fatal("the stored form must be the hash, not the token")
	}
	if !SameSecret("setup", "setup") || SameSecret("setup", "Setup") || SameSecret("", "") {
		t.Fatal("SameSecret")
	}
}

func TestViewerTokenIsBoundToProject(t *testing.T) {
	s := NewSigner("secret")
	tok := s.IssueViewer("p_demo", time.Minute)
	if p, ok := s.Viewer(tok); !ok || p != "p_demo" {
		t.Fatalf("Viewer(%q) = %q, %v", tok, p, ok)
	}
	// Re-pointing the token at another project invalidates the signature.
	if _, ok := s.Viewer(strings.Replace(tok, "p_demo", "p_other", 1)); ok {
		t.Fatal("token for another project accepted")
	}
	// Extending the expiry invalidates the signature.
	parts := strings.Split(tok, ".")
	parts[len(parts)-2] = "99999999999"
	if _, ok := s.Viewer(strings.Join(parts, ".")); ok {
		t.Fatal("token with edited expiry accepted")
	}
	if _, ok := s.Viewer(s.IssueViewer("p_demo", -time.Minute)); ok {
		t.Fatal("expired viewer token accepted")
	}
	if _, ok := NewSigner("other").Viewer(tok); ok {
		t.Fatal("token signed with a different secret accepted")
	}
	// Without a secret each signer gets its own random key: never one an attacker could derive.
	noSecret := NewSigner("")
	if _, ok := noSecret.Viewer(noSecret.IssueViewer("p", time.Minute)); !ok {
		t.Fatal("random key not stable within a signer")
	}
	if _, ok := NewSigner("").Viewer(noSecret.IssueViewer("p", time.Minute)); ok {
		t.Fatal("two signers without a secret share a key")
	}
	for _, bad := range []string{"v.", "v..", "v.p.1", "v.p.x.sig", "v", "", "abc.def"} {
		if _, ok := s.Viewer(bad); ok {
			t.Fatalf("malformed token %q accepted", bad)
		}
	}
}
