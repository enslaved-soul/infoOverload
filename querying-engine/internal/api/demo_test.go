package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/auth"
)

// These tests need no database: they only exercise the paths where access is refused or resolved before any query runs.
func demoHandler() (*Handler, *auth.Admin) {
	a := auth.New("pw", "secret")
	h := NewHandler(nil, nil, nil, a).WithDemoProject("p_demo")
	return h, a
}

func serve(h *Handler, method, path, token string, hdr map[string]string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	h.Register(mux)
	req := httptest.NewRequest(method, path, strings.NewReader("{}"))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestViewerCannotUseAdminEndpoints(t *testing.T) {
	h, a := demoHandler()
	viewer := a.IssueViewer("p_demo", time.Minute)
	for _, tc := range []struct{ method, path string }{
		{"POST", "/v1/admin/projects"},
		{"GET", "/v1/admin/projects/p_demo/keys"},
		{"POST", "/v1/admin/projects/p_demo/keys"},
		{"DELETE", "/v1/admin/keys/rk_abc"},
		{"POST", "/v1/admin/projects/p_demo/dashboards"},
		{"PUT", "/v1/admin/dashboards/d1"},
		{"DELETE", "/v1/admin/dashboards/d1"},
	} {
		if rec := serve(h, tc.method, tc.path, viewer, nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s as viewer = %d, want 401", tc.method, tc.path, rec.Code)
		}
	}
}

func TestViewerCannotReadOtherProjectsDashboards(t *testing.T) {
	h, a := demoHandler()
	if rec := serve(h, "GET", "/v1/admin/projects/p_other/dashboards", a.IssueViewer("p_demo", time.Minute), nil); rec.Code != http.StatusForbidden {
		t.Errorf("viewer reading another project's dashboards = %d, want 403", rec.Code)
	}
}

func TestAnonymousAndForgedTokensAreRejected(t *testing.T) {
	h, a := demoHandler()
	if rec := serve(h, "GET", "/v1/admin/projects", "", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous project list = %d, want 401", rec.Code)
	}
	// A viewer token for some other project is not a demo viewer.
	if rec := serve(h, "GET", "/v1/admin/projects", a.IssueViewer("p_other", time.Minute), nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("viewer token for another project = %d, want 401", rec.Code)
	}
	if rec := serve(h, "GET", "/v1/admin/projects", auth.New("pw", "different").IssueViewer("p_demo", time.Minute), nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("token signed with another secret = %d, want 401", rec.Code)
	}
}

func TestViewerIsPinnedToDemoProjectForQueries(t *testing.T) {
	h, a := demoHandler()
	req := httptest.NewRequest("POST", "/v1/query", nil)
	req.Header.Set("Authorization", "Bearer "+a.IssueViewer("p_demo", time.Minute))
	req.Header.Set("X-Project-Id", "p_secret") // must be ignored
	if id, ok := h.projectID(req); !ok || id != "p_demo" {
		t.Errorf("projectID = %q, %v; want p_demo", id, ok)
	}
}

func TestDemoDisabledByDefault(t *testing.T) {
	a := auth.New("pw", "secret")
	h := NewHandler(nil, nil, nil, a) // no demo project
	if rec := serve(h, "GET", "/v1/auth/config", "", nil); !strings.Contains(rec.Body.String(), `"demo":false`) {
		t.Errorf("config = %s, want demo false", rec.Body.String())
	}
	if rec := serve(h, "POST", "/v1/auth/demo", "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("demo login with demo disabled = %d, want 404", rec.Code)
	}
	// Even a validly signed viewer token is useless when the demo is off.
	if rec := serve(h, "GET", "/v1/admin/projects", a.IssueViewer("p_demo", time.Minute), nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("viewer token with demo disabled = %d, want 401", rec.Code)
	}
}

func TestAuthConfigReportsDemo(t *testing.T) {
	h, _ := demoHandler()
	if rec := serve(h, "GET", "/v1/auth/config", "", nil); !strings.Contains(rec.Body.String(), `"demo":true`) {
		t.Errorf("config = %s, want demo true", rec.Body.String())
	}
}
