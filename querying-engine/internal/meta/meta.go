// Package meta stores the app's own data in Postgres: projects, API keys, saved dashboards and cohorts (this file),
// and users, sessions, invites and the audit log (users.go). Events, identity links and person properties stay in
// ClickHouse; this package also creates those two ClickHouse side tables and deletes a project's events.
package meta

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("already exists")
)

type Project struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	// Role is what the caller may do in this project (admin | editor | viewer); set by the API, not stored here.
	Role string `json:"role,omitempty"`
}

type Key struct {
	Key       string    `json:"key"`
	ProjectID string    `json:"project_id"`
	Kind      string    `json:"kind"` // "write" or "read"
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type Dashboard struct {
	ID        string          `json:"id"`
	ProjectID string          `json:"project_id"`
	Name      string          `json:"name"`
	Items     json.RawMessage `json:"items"`
	CreatedAt time.Time       `json:"created_at"`
}

// Cohort is a saved behavioural cohort; Definition is a query.CohortDef as JSON.
type Cohort struct {
	ID         string          `json:"id"`
	ProjectID  string          `json:"project_id"`
	Name       string          `json:"name"`
	Definition json.RawMessage `json:"definition"`
	CreatedAt  time.Time       `json:"created_at"`
}

type Store struct {
	db *pgxpool.Pool
	ch driver.Conn

	mu     sync.Mutex
	cache  map[string]cachedKey
	merges map[string]cachedMerges // project -> merged event names
}

type cachedKey struct {
	project string
	ok      bool
	exp     time.Time
}

func New(db *pgxpool.Pool, ch driver.Conn) *Store {
	return &Store{db: db, ch: ch, cache: make(map[string]cachedKey), merges: make(map[string]cachedMerges)}
}

// DB exposes the pool for health checks.
func (s *Store) DB() *pgxpool.Pool { return s.db }

// EnsureClickHouse creates the ClickHouse side tables queries read. The ingestor creates the same tables and the
// materialized views that fill them; creating them here too means queries work whichever service starts first.
func (s *Store) EnsureClickHouse(ctx context.Context) error {
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS identities (
			project_id LowCardinality(String), anon_id String, user_id String, ts DateTime64(3, 'UTC')
		) ENGINE = ReplacingMergeTree(ts) ORDER BY (project_id, anon_id)`,
		`CREATE TABLE IF NOT EXISTS person_props (
			project_id LowCardinality(String), person String, key String, value String, ts DateTime64(3, 'UTC')
		) ENGINE = ReplacingMergeTree(ts) ORDER BY (project_id, person, key)`,
	} {
		if err := s.ch.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// Bootstrap creates a default project with one write and one read key when none exist.
func (s *Store) Bootstrap(ctx context.Context) (created bool, p Project, w, r Key, err error) {
	projects, err := s.Projects(ctx)
	if err != nil || len(projects) > 0 {
		return false, Project{}, Key{}, Key{}, err
	}
	if p, err = s.CreateProject(ctx, "Default"); err != nil {
		return
	}
	if w, err = s.CreateKey(ctx, p.ID, "write", "default"); err != nil {
		return
	}
	r, err = s.CreateKey(ctx, p.ID, "read", "default")
	return true, p, w, r, err
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// notFound maps "no rows" to ErrNotFound and unique violations to ErrConflict.
func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return ErrConflict
	}
	return err
}

func exec(ctx context.Context, db *pgxpool.Pool, sql string, args ...any) error {
	tag, err := db.Exec(ctx, sql, args...)
	if err != nil {
		return notFound(err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- projects ----

func (s *Store) Projects(ctx context.Context) ([]Project, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name, created_at FROM projects ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Project, error) {
		var p Project
		err := r.Scan(&p.ID, &p.Name, &p.CreatedAt)
		return p, err
	})
}

func (s *Store) Project(ctx context.Context, id string) (Project, error) {
	var p Project
	err := s.db.QueryRow(ctx, `SELECT id, name, created_at FROM projects WHERE id = $1`, id).Scan(&p.ID, &p.Name, &p.CreatedAt)
	return p, notFound(err)
}

func (s *Store) CreateProject(ctx context.Context, name string) (Project, error) {
	p := Project{ID: "p_" + randHex(4), Name: name, CreatedAt: time.Now().UTC()}
	_, err := s.db.Exec(ctx, `INSERT INTO projects (id, name, created_at) VALUES ($1, $2, $3)`, p.ID, p.Name, p.CreatedAt)
	return p, notFound(err)
}

func (s *Store) RenameProject(ctx context.Context, id, name string) error {
	return exec(ctx, s.db, `UPDATE projects SET name = $2 WHERE id = $1`, id, name)
}

// EnsureProject creates a project with a fixed id unless it already exists (used by the built-in demo).
func (s *Store) EnsureProject(ctx context.Context, id, name string) (Project, error) {
	if _, err := s.db.Exec(ctx, `INSERT INTO projects (id, name) VALUES ($1, $2) ON CONFLICT (id) DO NOTHING`, id, name); err != nil {
		return Project{}, err
	}
	return s.Project(ctx, id)
}

// ClearProjectContent deletes a project's events, identity links and person properties (ClickHouse mutations,
// synchronous) and its cohorts and dashboards, keeping the project, its keys and its members.
func (s *Store) ClearProjectContent(ctx context.Context, id string) error {
	for _, q := range []string{
		`ALTER TABLE events DELETE WHERE project_id = ? SETTINGS mutations_sync = 1`,
		`ALTER TABLE identities DELETE WHERE project_id = ? SETTINGS mutations_sync = 1`,
		`ALTER TABLE person_props DELETE WHERE project_id = ? SETTINGS mutations_sync = 1`,
	} {
		if err := s.ch.Exec(ctx, q, id); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM cohorts WHERE project_id = $1`, id); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `DELETE FROM dashboards WHERE project_id = $1`, id)
	return err
}

// DeleteProject removes a project for good: its events in ClickHouse, then the project row, which takes its keys,
// dashboards, cohorts and memberships with it.
func (s *Store) DeleteProject(ctx context.Context, id string) error {
	if _, err := s.Project(ctx, id); err != nil {
		return err
	}
	if err := s.ClearProjectContent(ctx, id); err != nil {
		return err
	}
	s.dropKeyCache()
	return exec(ctx, s.db, `DELETE FROM projects WHERE id = $1`, id)
}

// ---- keys ----

func (s *Store) Keys(ctx context.Context, projectID string) ([]Key, error) {
	rows, err := s.db.Query(ctx, `
		SELECT key, project_id, kind, name, created_at FROM api_keys
		WHERE project_id = $1 AND revoked_at IS NULL ORDER BY created_at, key`, projectID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanKey)
}

func scanKey(r pgx.CollectableRow) (Key, error) {
	var k Key
	err := r.Scan(&k.Key, &k.ProjectID, &k.Kind, &k.Name, &k.CreatedAt)
	return k, err
}

// Key returns one live key.
func (s *Store) Key(ctx context.Context, key string) (Key, error) {
	rows, err := s.db.Query(ctx, `SELECT key, project_id, kind, name, created_at FROM api_keys WHERE key = $1 AND revoked_at IS NULL`, key)
	if err != nil {
		return Key{}, err
	}
	k, err := pgx.CollectExactlyOneRow(rows, scanKey)
	return k, notFound(err)
}

func (s *Store) CreateKey(ctx context.Context, projectID, kind, name string) (Key, error) {
	prefix := "wk_"
	if kind == "read" {
		prefix = "rk_"
	}
	k := Key{Key: prefix + randHex(16), ProjectID: projectID, Kind: kind, Name: name, CreatedAt: time.Now().UTC()}
	_, err := s.db.Exec(ctx, `INSERT INTO api_keys (key, project_id, kind, name, created_at) VALUES ($1, $2, $3, $4, $5)`,
		k.Key, k.ProjectID, k.Kind, k.Name, k.CreatedAt)
	return k, notFound(err)
}

func (s *Store) RevokeKey(ctx context.Context, key string) error {
	s.mu.Lock()
	delete(s.cache, "read:"+key)
	s.mu.Unlock()
	return exec(ctx, s.db, `UPDATE api_keys SET revoked_at = now() WHERE key = $1 AND revoked_at IS NULL`, key)
}

func (s *Store) dropKeyCache() {
	s.mu.Lock()
	s.cache = make(map[string]cachedKey)
	s.mu.Unlock()
}

// LookupReadKey resolves a read key to its project, caching results briefly.
func (s *Store) LookupReadKey(ctx context.Context, key string) (string, bool) {
	ck := "read:" + key
	s.mu.Lock()
	if c, ok := s.cache[ck]; ok && time.Now().Before(c.exp) {
		s.mu.Unlock()
		return c.project, c.ok
	}
	s.mu.Unlock()

	var project string
	err := s.db.QueryRow(ctx, `SELECT project_id FROM api_keys WHERE key = $1 AND kind = 'read' AND revoked_at IS NULL`, key).Scan(&project)
	ok := err == nil
	if err != nil && ctx.Err() != nil {
		return "", false // don't cache a cancelled lookup
	}
	ttl := 10 * time.Second
	if !ok {
		ttl = 3 * time.Second
	}
	s.mu.Lock()
	if len(s.cache) > 10000 {
		s.cache = make(map[string]cachedKey)
	}
	s.cache[ck] = cachedKey{project: project, ok: ok, exp: time.Now().Add(ttl)}
	s.mu.Unlock()
	return project, ok
}

// ---- dashboards ----

func scanDashboard(r pgx.CollectableRow) (Dashboard, error) {
	var d Dashboard
	var items string
	err := r.Scan(&d.ID, &d.ProjectID, &d.Name, &items, &d.CreatedAt)
	d.Items = json.RawMessage(items)
	return d, err
}

func (s *Store) Dashboards(ctx context.Context, projectID string) ([]Dashboard, error) {
	rows, err := s.db.Query(ctx, `SELECT id, project_id, name, items::text, created_at FROM dashboards WHERE project_id = $1 ORDER BY created_at, id`, projectID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanDashboard)
}

func (s *Store) Dashboard(ctx context.Context, id string) (Dashboard, error) {
	rows, err := s.db.Query(ctx, `SELECT id, project_id, name, items::text, created_at FROM dashboards WHERE id = $1`, id)
	if err != nil {
		return Dashboard{}, err
	}
	d, err := pgx.CollectExactlyOneRow(rows, scanDashboard)
	return d, notFound(err)
}

func (s *Store) CreateDashboard(ctx context.Context, projectID, name string) (Dashboard, error) {
	d := Dashboard{ID: "d_" + randHex(4), ProjectID: projectID, Name: name, Items: json.RawMessage("[]"), CreatedAt: time.Now().UTC()}
	_, err := s.db.Exec(ctx, `INSERT INTO dashboards (id, project_id, name, items, created_at) VALUES ($1, $2, $3, '[]', $4)`, d.ID, d.ProjectID, d.Name, d.CreatedAt)
	return d, notFound(err)
}

func (s *Store) UpdateDashboard(ctx context.Context, id, name string, items json.RawMessage) (Dashboard, error) {
	var itemsArg any // nil keeps the current items
	if items != nil {
		itemsArg = string(items)
	}
	if err := exec(ctx, s.db, `
		UPDATE dashboards SET name = COALESCE(NULLIF($2, ''), name), items = COALESCE($3::jsonb, items), updated_at = now()
		WHERE id = $1`, id, name, itemsArg); err != nil {
		return Dashboard{}, err
	}
	return s.Dashboard(ctx, id)
}

func (s *Store) DeleteDashboard(ctx context.Context, id string) error {
	return exec(ctx, s.db, `DELETE FROM dashboards WHERE id = $1`, id)
}

// ---- cohorts ----

func scanCohort(r pgx.CollectableRow) (Cohort, error) {
	var c Cohort
	var def string
	err := r.Scan(&c.ID, &c.ProjectID, &c.Name, &def, &c.CreatedAt)
	c.Definition = json.RawMessage(def)
	return c, err
}

func (s *Store) Cohorts(ctx context.Context, projectID string) ([]Cohort, error) {
	rows, err := s.db.Query(ctx, `SELECT id, project_id, name, definition::text, created_at FROM cohorts WHERE project_id = $1 ORDER BY created_at, id`, projectID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanCohort)
}

// Cohort returns one cohort; it is ErrNotFound unless it belongs to projectID (when projectID is set).
func (s *Store) Cohort(ctx context.Context, projectID, id string) (Cohort, error) {
	rows, err := s.db.Query(ctx, `SELECT id, project_id, name, definition::text, created_at FROM cohorts WHERE id = $1`, id)
	if err != nil {
		return Cohort{}, err
	}
	c, err := pgx.CollectExactlyOneRow(rows, scanCohort)
	if err != nil || (projectID != "" && c.ProjectID != projectID) {
		return Cohort{}, ErrNotFound
	}
	return c, nil
}

func (s *Store) CreateCohort(ctx context.Context, projectID, name string, def json.RawMessage) (Cohort, error) {
	c := Cohort{ID: "c_" + randHex(4), ProjectID: projectID, Name: name, Definition: def, CreatedAt: time.Now().UTC()}
	_, err := s.db.Exec(ctx, `INSERT INTO cohorts (id, project_id, name, definition, created_at) VALUES ($1, $2, $3, $4::jsonb, $5)`,
		c.ID, c.ProjectID, c.Name, string(c.Definition), c.CreatedAt)
	return c, notFound(err)
}

func (s *Store) UpdateCohort(ctx context.Context, id, name string, def json.RawMessage) (Cohort, error) {
	var defArg any
	if def != nil {
		defArg = string(def)
	}
	if err := exec(ctx, s.db, `
		UPDATE cohorts SET name = COALESCE(NULLIF($2, ''), name), definition = COALESCE($3::jsonb, definition), updated_at = now()
		WHERE id = $1`, id, name, defArg); err != nil {
		return Cohort{}, err
	}
	return s.Cohort(ctx, "", id)
}

func (s *Store) DeleteCohort(ctx context.Context, id string) error {
	return exec(ctx, s.db, `DELETE FROM cohorts WHERE id = $1`, id)
}
