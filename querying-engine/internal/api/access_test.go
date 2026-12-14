package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/alerts"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
)

// These tests need no database: they exercise the paths where access is refused or resolved before any query runs.
func testHandler(demo string) (*Handler, *auth.Signer) {
	s := auth.NewSigner("secret")
	h := NewHandler(nil, nil, nil, s, "setup-code").WithDemoProject(demo).WithAlerts(&alerts.Runner{Notifier: alerts.NewNotifier(false)})
	return h, s
}

func serve(h *Handler, method, path string, cookies map[string]string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader("{}"))
	for k, v := range cookies {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.Routes().ServeHTTP(rec, req)
	return rec
}

var xrw = map[string]string{"X-Requested-With": "infooverload"}

func TestDemoVisitorCannotChangeAnything(t *testing.T) {
	h, s := testHandler("p_demo")
	demo := map[string]string{demoCookie: s.IssueViewer("p_demo", time.Minute)}
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"POST", "/v1/admin/projects", 401},             // owners and admins only
		{"DELETE", "/v1/admin/projects/p_demo", 401},    // owners and admins only
		{"PATCH", "/v1/admin/projects/p_demo", 403},     // project admin only
		{"GET", "/v1/admin/projects/p_demo/keys", 403},  // project admin only
		{"POST", "/v1/admin/projects/p_demo/keys", 403}, // project admin only
		{"DELETE", "/v1/admin/keys/rk_abc", 403},        // read-only access
		{"POST", "/v1/admin/projects/p_demo/dashboards", 403},
		{"PUT", "/v1/admin/dashboards/d1", 403},
		{"DELETE", "/v1/admin/dashboards/d1", 403},
		{"POST", "/v1/admin/projects/p_demo/cohorts", 403},
		{"PUT", "/v1/admin/cohorts/c1", 403},
		{"GET", "/v1/admin/users", 401},
		{"POST", "/v1/admin/invites", 401},
		{"GET", "/v1/admin/audit", 401},
		{"GET", "/v1/admin/system", 401}, // control panel: owners and admins
		{"PUT", "/v1/admin/system/settings", 401},
		{"POST", "/v1/admin/system/actions", 401},
		{"POST", "/v1/admin/demo", 401},
		{"POST", "/v1/auth/password", 401},
		{"GET", "/v1/admin/projects/p_other/dashboards", 403},      // another project
		{"PUT", "/v1/admin/projects/p_demo/definitions", 403},      // editors
		{"DELETE", "/v1/admin/projects/p_demo/people/user_1", 403}, // project admins, signed in
		{"GET", "/v1/admin/projects/p_demo/alerts", 403},           // alerts: project admins only
		{"POST", "/v1/admin/projects/p_demo/alerts", 403},
		{"PUT", "/v1/admin/alerts/al_1", 403},
		{"DELETE", "/v1/admin/alerts/al_1", 403},
		{"POST", "/v1/admin/alerts/al_1/test", 403},
		{"GET", "/v1/admin/alerts/al_1/events", 403},
		{"POST", "/v1/admin/projects/p_demo/annotations", 403}, // notes: editors
		{"POST", "/v1/admin/dashboards/d1/shares", 403},        // share links: editors
		{"POST", "/v1/admin/projects/p_demo/import", 403},      // import: project admins
		{"DELETE", "/v1/admin/shares/sh_1", 403},
		{"POST", "/v1/admin/dashboards/d1/digests", 403}, // digests: project admins
		{"PUT", "/v1/admin/digests/dg_1", 403},
		{"POST", "/v1/admin/digests/dg_1/send", 403},
		{"DELETE", "/v1/admin/annotations/an_1", 403},
		{"GET", "/v1/admin/projects/p_demo/deletions", 403}, // bulk deletion: signed-in people only
		{"POST", "/v1/admin/projects/p_demo/deletions/preview", 403},
		{"POST", "/v1/admin/projects/p_demo/deletions", 403},
		{"GET", "/v1/ai", 401},                   // AI: signed-in people only, so a demo never spends the key
		{"POST", "/v1/ai/ask", 403},              // (403: demo passes are read-only)
		{"GET", "/v1/admin/ai/connections", 401}, // managing AI: owners, admins, and people they allowed
		{"POST", "/v1/admin/ai/connections", 401},
		{"PATCH", "/v1/admin/ai/connections/ai_1", 401},
		{"DELETE", "/v1/admin/ai/connections/ai_1", 401},
		{"POST", "/v1/admin/ai/connections/ai_1/test", 401},
	} {
		if rec := serve(h, tc.method, tc.path, demo, xrw); rec.Code != tc.want {
			t.Errorf("%s %s as demo visitor = %d (%s), want %d", tc.method, tc.path, rec.Code, strings.TrimSpace(rec.Body.String()), tc.want)
		}
	}
}

func TestDemoVisitorIsPinnedToTheDemoProject(t *testing.T) {
	h, s := testHandler("p_demo")
	req := httptest.NewRequest("POST", "/v1/query", nil)
	req.AddCookie(&http.Cookie{Name: demoCookie, Value: s.IssueViewer("p_demo", time.Minute)})
	req.Header.Set("X-Project-Id", "p_secret") // must be ignored
	if id, ok := h.projectFor(httptest.NewRecorder(), req); !ok || id != "p_demo" {
		t.Errorf("projectFor = %q, %v; want p_demo", id, ok)
	}
}

func TestForgedExpiredOrForeignTokensAreRejected(t *testing.T) {
	h, s := testHandler("p_demo")
	for name, tok := range map[string]string{
		"other project":  s.IssueViewer("p_other", time.Minute),
		"other secret":   auth.NewSigner("different").IssueViewer("p_demo", time.Minute),
		"expired":        s.IssueViewer("p_demo", -time.Minute),
		"garbage":        "v.p_demo.1.abc",
		"session forged": "",
	} {
		if rec := serve(h, "GET", "/v1/auth/me", map[string]string{demoCookie: tok}, nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: /v1/auth/me = %d, want 401", name, rec.Code)
		}
	}
	if rec := serve(h, "GET", "/v1/admin/projects", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous project list = %d, want 401", rec.Code)
	}
}

func TestCSRFHeaderRequiredForCookieAndSignInRequests(t *testing.T) {
	h, s := testHandler("p_demo")
	demo := map[string]string{demoCookie: s.IssueViewer("p_demo", time.Minute)}
	if rec := serve(h, "POST", "/v1/query", demo, nil); rec.Code != http.StatusForbidden {
		t.Errorf("cookie POST without X-Requested-With = %d, want 403", rec.Code)
	}
	for _, path := range []string{"/v1/auth/login", "/v1/auth/setup", "/v1/auth/demo", "/v1/auth/logout", "/v1/auth/links/abc"} {
		if rec := serve(h, "POST", path, nil, nil); rec.Code != http.StatusForbidden {
			t.Errorf("POST %s without X-Requested-With = %d, want 403", path, rec.Code)
		}
	}
	// Scripts with read keys send no cookies and need no header: this one is refused for the (unknown) key, not CSRF.
	if rec := serve(h, "POST", "/v1/query", nil, map[string]string{"X-Read-Key": "rk_unknown"}); rec.Code != http.StatusUnauthorized {
		t.Errorf("read-key POST = %d, want 401 (unknown key)", rec.Code)
	}
	// Reads never need the header.
	if rec := serve(h, "GET", "/v1/auth/me", demo, nil); rec.Code != http.StatusOK {
		t.Errorf("GET /v1/auth/me as demo visitor = %d, want 200", rec.Code)
	}
}

func TestDemoDisabled(t *testing.T) {
	h, s := testHandler("")
	if rec := serve(h, "GET", "/v1/auth/config", nil, nil); !strings.Contains(rec.Body.String(), `"demo":false`) {
		t.Errorf("config = %s, want demo false", rec.Body.String())
	}
	if rec := serve(h, "POST", "/v1/auth/demo", nil, xrw); rec.Code != http.StatusNotFound {
		t.Errorf("demo sign-in with the demo off = %d, want 404", rec.Code)
	}
	// Even a validly signed demo token is useless when the demo is off.
	if rec := serve(h, "GET", "/v1/auth/me", map[string]string{demoCookie: s.IssueViewer("p_demo", time.Minute)}, nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("demo cookie with the demo off = %d, want 401", rec.Code)
	}
}

func TestProjectRoles(t *testing.T) {
	owner := &principal{user: &meta.User{Role: meta.RoleOwner}}
	admin := &principal{user: &meta.User{Role: meta.RoleAdmin}}
	member := &principal{user: &meta.User{Role: meta.RoleMember}, roles: map[string]string{"p1": "editor", "p2": "viewer"}}
	demo := &principal{demo: "p_demo"}
	key := &principal{readKey: "p1"}
	for _, c := range []struct {
		p       *principal
		project string
		want    string
	}{
		{owner, "anything", "admin"}, {admin, "anything", "admin"},
		{member, "p1", "editor"}, {member, "p2", "viewer"}, {member, "p3", ""},
		{demo, "p_demo", "viewer"}, {demo, "p1", ""},
		{key, "p1", "viewer"}, {key, "p2", ""},
		{nil, "p1", ""},
	} {
		if got := c.p.projectRole(c.project); got != c.want {
			t.Errorf("role of %+v in %s = %q, want %q", c.p, c.project, got, c.want)
		}
	}
	if !admin.instanceAdmin() || member.instanceAdmin() || demo.instanceAdmin() || !owner.owner() || admin.owner() {
		t.Error("instance roles")
	}
}

func TestCookiesAreHttpOnlyAndSecureOnHTTPS(t *testing.T) {
	h, _ := testHandler("p_demo")
	for _, c := range []struct {
		proto, setting string
		secure         bool
	}{{"https", "", true}, {"", "", false}, {"", "1", true}, {"https", "0", false}} {
		h.cookieSecure = c.setting
		req := httptest.NewRequest("POST", "/", nil)
		if c.proto != "" {
			req.Header.Set("X-Forwarded-Proto", c.proto)
		}
		rec := httptest.NewRecorder()
		h.setCookie(rec, req, sessionCookie, "tok", time.Hour)
		ck := rec.Result().Cookies()[0]
		if !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || ck.Secure != c.secure {
			t.Errorf("proto %q setting %q: cookie %+v, want HttpOnly, SameSite=Lax, Secure=%v", c.proto, c.setting, ck, c.secure)
		}
	}
}
