package auth

import (
	"strings"
	"testing"
	"time"
)

func TestAdminTokenRoundTrip(t *testing.T) {
	a := New("pw", "secret")
	if !a.Verify(a.Issue(time.Minute)) {
		t.Fatal("fresh admin token rejected")
	}
	if a.Verify(a.Issue(-time.Minute)) {
		t.Fatal("expired admin token accepted")
	}
	if a.Verify("garbage") || a.Verify("") {
		t.Fatal("garbage accepted")
	}
}

func TestViewerTokenIsBoundToProjectAndNeverAdmin(t *testing.T) {
	a := New("pw", "secret")
	tok := a.IssueViewer("p_demo", time.Minute)

	if p, ok := a.Viewer(tok); !ok || p != "p_demo" {
		t.Fatalf("Viewer(%q) = %q, %v", tok, p, ok)
	}
	if a.Verify(tok) {
		t.Fatal("a viewer token must never pass as an admin token")
	}
	if _, ok := a.Viewer(a.Issue(time.Minute)); ok {
		t.Fatal("an admin token must not parse as a viewer token")
	}
}

func TestViewerTokenRejectsTamperingAndExpiry(t *testing.T) {
	a := New("pw", "secret")
	tok := a.IssueViewer("p_demo", time.Minute)

	// Re-pointing the token at another project invalidates the signature.
	if _, ok := a.Viewer(strings.Replace(tok, "p_demo", "p_other", 1)); ok {
		t.Fatal("token for another project accepted")
	}
	// Extending the expiry invalidates the signature.
	parts := strings.Split(tok, ".")
	parts[len(parts)-2] = "99999999999"
	if _, ok := a.Viewer(strings.Join(parts, ".")); ok {
		t.Fatal("token with edited expiry accepted")
	}
	if _, ok := a.Viewer(a.IssueViewer("p_demo", -time.Minute)); ok {
		t.Fatal("expired viewer token accepted")
	}
	// Another secret cannot forge one.
	if _, ok := New("pw", "other").Viewer(tok); ok {
		t.Fatal("token signed with a different secret accepted")
	}
	for _, bad := range []string{"v.", "v..", "v.p.1", "v.p.x.sig", "v"} {
		if _, ok := a.Viewer(bad); ok {
			t.Fatalf("malformed token %q accepted", bad)
		}
	}
}
