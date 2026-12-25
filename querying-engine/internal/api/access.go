package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/meta"
)

// Who can call the API, and what they may do:
//
//	signed-in user   session cookie (io_session); instance role owner/admin = admin of every project,
//	                 member = the role they were given per project (viewer < editor < admin)
//	demo visitor     demo cookie (io_demo), a signed token: viewer of the demo project only
//	read key         X-Read-Key header or ?read_key=: viewer of the key's project (scripts)
const (
	sessionCookie = "io_session"
	demoCookie    = "io_demo"
)

type principal struct {
	user    *meta.User
	roles   map[string]string // project -> role, for members
	session string            // hash of the session token
	demo    string            // demo visitor: the demo project
	readKey string            // read key: its project
}

var rank = map[string]int{meta.ProjectViewer: 1, meta.ProjectEditor: 2, meta.ProjectAdmin: 3}

func (p *principal) instanceAdmin() bool {
	return p != nil && p.user != nil && (p.user.Role == meta.RoleOwner || p.user.Role == meta.RoleAdmin)
}

func (p *principal) owner() bool { return p != nil && p.user != nil && p.user.Role == meta.RoleOwner }

// projectRole is the caller's role in a project, "" for no access.
func (p *principal) projectRole(id string) string {
	switch {
	case p == nil || id == "":
		return ""
	case p.instanceAdmin():
		return meta.ProjectAdmin
	case p.user != nil:
		return p.roles[id]
	case p.demo != "" && p.demo == id:
		return meta.ProjectViewer
	case p.readKey != "" && p.readKey == id:
		return meta.ProjectViewer
	}
	return ""
}

// defaultProject is the project a demo visitor or read key implies when the request names none.
func (p *principal) defaultProject() string {
	if p.demo != "" {
		return p.demo
	}
	return p.readKey
}

func (p *principal) email() string {
	if p != nil && p.user != nil {
		return p.user.Email
	}
	return ""
}

func (p *principal) userID() string {
	if p != nil && p.user != nil {
		return p.user.ID
	}
	return ""
}

type ctxKey struct{}

// who identifies the caller (cached on the request). Nil when there are no valid credentials.
func (h *Handler) who(r *http.Request) *principal {
	if p, ok := r.Context().Value(ctxKey{}).(*principal); ok {
		return p
	}
	p := h.identify(r)
	*r = *r.WithContext(context.WithValue(r.Context(), ctxKey{}, p))
	return p
}

func (h *Handler) identify(r *http.Request) *principal {
	ctx, cancel := context.WithTimeout(r.Context(), queryTimeout)
	defer cancel()
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" && h.meta != nil {
		hash := hashToken(c.Value)
		if u, err := h.meta.SessionUser(ctx, hash); err == nil {
			roles := map[string]string{}
			for _, m := range u.Projects {
				roles[m.ProjectID] = m.Role
			}
			return &principal{user: &u, roles: roles, session: hash}
		}
	}
	if c, err := r.Cookie(demoCookie); err == nil && h.demo() != "" {
		if p, ok := h.signer.Viewer(c.Value); ok && p == h.demo() {
			return &principal{demo: p}
		}
	}
	key := r.Header.Get("X-Read-Key")
	if key == "" {
		key = r.URL.Query().Get("read_key")
	}
	if key != "" {
		if p, ok := h.readKeys[key]; ok {
			return &principal{readKey: p}
		}
		if h.meta != nil {
			if p, ok := h.meta.LookupReadKey(ctx, key); ok {
				return &principal{readKey: p}
			}
		}
	}
	return nil
}

// can checks that the caller has at least role `min` in a project, answering 401/403 itself if not.
func (h *Handler) can(w http.ResponseWriter, r *http.Request, projectID, min string) (*principal, bool) {
	p := h.who(r)
	if p == nil {
		http.Error(w, "sign in required", http.StatusUnauthorized)
		return nil, false
	}
	role := p.projectRole(projectID)
	if role == "" {
		http.Error(w, "you don't have access to this project", http.StatusForbidden)
		return nil, false
	}
	if rank[role] < rank[min] {
		http.Error(w, "your role in this project ("+role+") can't do this; ask an admin", http.StatusForbidden)
		return nil, false
	}
	return p, true
}

// projectID resolves the project for an analytics call (X-Project-Id, or the demo/read-key project) and checks
// that the caller can read it. On failure it answers the request and returns false.
func (h *Handler) projectFor(w http.ResponseWriter, r *http.Request) (string, bool) {
	p := h.who(r)
	if p == nil {
		http.Error(w, "sign in or send a read key", http.StatusUnauthorized)
		return "", false
	}
	id := r.Header.Get("X-Project-Id")
	if p.demo != "" || p.readKey != "" {
		id = p.defaultProject() // pinned: a demo visitor or read key never reaches another project
	}
	if id == "" {
		http.Error(w, "X-Project-Id is required", http.StatusBadRequest)
		return "", false
	}
	if _, ok := h.can(w, r, id, meta.ProjectViewer); !ok {
		return "", false
	}
	return id, true
}

// signedIn requires a signed-in user (not a demo visitor or read key).
func (h *Handler) signedIn(next func(http.ResponseWriter, *http.Request, *principal)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := h.who(r)
		if p == nil || p.user == nil {
			http.Error(w, "sign in required", http.StatusUnauthorized)
			return
		}
		next(w, r, p)
	}
}

// instanceAdmin requires an owner or admin.
func (h *Handler) instanceAdmin(next func(http.ResponseWriter, *http.Request, *principal)) http.HandlerFunc {
	return h.signedIn(func(w http.ResponseWriter, r *http.Request, p *principal) {
		if !p.instanceAdmin() {
			http.Error(w, "only owners and admins can do this", http.StatusForbidden)
			return
		}
		next(w, r, p)
	})
}

// Protect guards cookie-authenticated requests against cross-site request forgery: every state-changing request
// that carries a sign-in cookie, and every sign-in request, must include X-Requested-With. A plain HTML form or
// a cross-site fetch cannot add that header without a CORS preflight, which credentialed requests fail here.
// Scripts using read keys (no cookies) are unaffected.
func (h *Handler) Protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			_, e1 := r.Cookie(sessionCookie)
			_, e2 := r.Cookie(demoCookie)
			if (e1 == nil || e2 == nil || strings.HasPrefix(r.URL.Path, "/v1/auth/")) && r.Header.Get("X-Requested-With") == "" {
				http.Error(w, "missing X-Requested-With header", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// Routes is the API with CSRF protection applied.
func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	h.Register(mux)
	return h.Protect(h.clearAfterAdminWrites(mux))
}

func (h *Handler) audit(ctx context.Context, p *principal, action, target string, detail map[string]any) {
	if h.meta == nil {
		return
	}
	if err := h.meta.Audit(ctx, p.userID(), p.email(), action, target, detail); err != nil {
		logf("audit %s: %v", action, err)
	}
}
