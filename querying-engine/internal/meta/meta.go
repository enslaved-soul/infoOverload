// Package meta stores projects, API keys and saved dashboards in ClickHouse.
// Tables use ReplacingMergeTree(version): an update inserts a row with a higher
// version and reads use FINAL. The api_keys DDL is duplicated in the ingestor
// (it only reads it) so either service can start first.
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
)

var ErrNotFound = errors.New("not found")

type Project struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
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

type Store struct {
	conn driver.Conn

	mu    sync.Mutex
	cache map[string]cachedKey
}

type cachedKey struct {
	project string
	ok      bool
	exp     time.Time
}

func New(conn driver.Conn) *Store {
	return &Store{conn: conn, cache: make(map[string]cachedKey)}
}

func (s *Store) EnsureSchema(ctx context.Context) error {
	ddl := []string{
		`CREATE TABLE IF NOT EXISTS projects (
			id String, name String, deleted UInt8,
			created_at DateTime64(3, 'UTC'), version UInt64
		) ENGINE = ReplacingMergeTree(version) ORDER BY id`,
		`CREATE TABLE IF NOT EXISTS api_keys (
			key String, project_id String, kind LowCardinality(String), name String, revoked UInt8,
			created_at DateTime64(3, 'UTC'), version UInt64
		) ENGINE = ReplacingMergeTree(version) ORDER BY key`,
		`CREATE TABLE IF NOT EXISTS dashboards (
			id String, project_id String, name String, items String, deleted UInt8,
			created_at DateTime64(3, 'UTC'), version UInt64
		) ENGINE = ReplacingMergeTree(version) ORDER BY id`,
	}
	for _, q := range ddl {
		if err := s.conn.Exec(ctx, q); err != nil {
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

func (s *Store) insert(ctx context.Context, table string, row ...any) error {
	batch, err := s.conn.PrepareBatch(ctx, "INSERT INTO "+table)
	if err != nil {
		return err
	}
	if err := batch.Append(row...); err != nil {
		_ = batch.Abort()
		return err
	}
	return batch.Send()
}

func version() uint64 { return uint64(time.Now().UnixNano()) }

// ---- projects ----

func (s *Store) Projects(ctx context.Context) ([]Project, error) {
	rows, err := s.conn.Query(ctx, `SELECT id, name, created_at FROM projects FINAL WHERE deleted = 0 ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Project{}
	for rows.Next() {
		var p Project
		if err := rows.Scan(&p.ID, &p.Name, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) CreateProject(ctx context.Context, name string) (Project, error) {
	p := Project{ID: "p_" + randHex(4), Name: name, CreatedAt: time.Now().UTC()}
	err := s.insert(ctx, "projects", p.ID, p.Name, uint8(0), p.CreatedAt, version())
	return p, err
}

// ---- keys ----

func (s *Store) Keys(ctx context.Context, projectID string) ([]Key, error) {
	rows, err := s.conn.Query(ctx, `
		SELECT key, project_id, kind, name, created_at FROM api_keys FINAL
		WHERE project_id = ? AND revoked = 0 ORDER BY created_at`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Key{}
	for rows.Next() {
		var k Key
		if err := rows.Scan(&k.Key, &k.ProjectID, &k.Kind, &k.Name, &k.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) CreateKey(ctx context.Context, projectID, kind, name string) (Key, error) {
	prefix := "wk_"
	if kind == "read" {
		prefix = "rk_"
	}
	k := Key{Key: prefix + randHex(16), ProjectID: projectID, Kind: kind, Name: name, CreatedAt: time.Now().UTC()}
	err := s.insert(ctx, "api_keys", k.Key, k.ProjectID, k.Kind, k.Name, uint8(0), k.CreatedAt, version())
	return k, err
}

func (s *Store) RevokeKey(ctx context.Context, key string) error {
	var k Key
	err := s.conn.QueryRow(ctx, `
		SELECT key, project_id, kind, name, created_at FROM api_keys FINAL
		WHERE key = ? AND revoked = 0`, key).Scan(&k.Key, &k.ProjectID, &k.Kind, &k.Name, &k.CreatedAt)
	if err != nil {
		return ErrNotFound
	}
	s.mu.Lock()
	delete(s.cache, "read:"+key)
	s.mu.Unlock()
	return s.insert(ctx, "api_keys", k.Key, k.ProjectID, k.Kind, k.Name, uint8(1), k.CreatedAt, version())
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
	err := s.conn.QueryRow(ctx, `
		SELECT project_id FROM api_keys FINAL
		WHERE key = ? AND kind = 'read' AND revoked = 0 LIMIT 1`, key).Scan(&project)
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

func (s *Store) Dashboards(ctx context.Context, projectID string) ([]Dashboard, error) {
	rows, err := s.conn.Query(ctx, `
		SELECT id, project_id, name, items, created_at FROM dashboards FINAL
		WHERE project_id = ? AND deleted = 0 ORDER BY created_at`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Dashboard{}
	for rows.Next() {
		var d Dashboard
		var items string
		if err := rows.Scan(&d.ID, &d.ProjectID, &d.Name, &items, &d.CreatedAt); err != nil {
			return nil, err
		}
		d.Items = json.RawMessage(items)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) CreateDashboard(ctx context.Context, projectID, name string) (Dashboard, error) {
	d := Dashboard{ID: "d_" + randHex(4), ProjectID: projectID, Name: name, Items: json.RawMessage("[]"), CreatedAt: time.Now().UTC()}
	err := s.insert(ctx, "dashboards", d.ID, d.ProjectID, d.Name, string(d.Items), uint8(0), d.CreatedAt, version())
	return d, err
}

func (s *Store) dashboard(ctx context.Context, id string) (Dashboard, error) {
	var d Dashboard
	var items string
	err := s.conn.QueryRow(ctx, `
		SELECT id, project_id, name, items, created_at FROM dashboards FINAL
		WHERE id = ? AND deleted = 0`, id).Scan(&d.ID, &d.ProjectID, &d.Name, &items, &d.CreatedAt)
	if err != nil {
		return d, ErrNotFound
	}
	d.Items = json.RawMessage(items)
	return d, nil
}

func (s *Store) UpdateDashboard(ctx context.Context, id, name string, items json.RawMessage) (Dashboard, error) {
	d, err := s.dashboard(ctx, id)
	if err != nil {
		return d, err
	}
	if name != "" {
		d.Name = name
	}
	if items != nil {
		d.Items = items
	}
	err = s.insert(ctx, "dashboards", d.ID, d.ProjectID, d.Name, string(d.Items), uint8(0), d.CreatedAt, version())
	return d, err
}

func (s *Store) DeleteDashboard(ctx context.Context, id string) error {
	d, err := s.dashboard(ctx, id)
	if err != nil {
		return err
	}
	return s.insert(ctx, "dashboards", d.ID, d.ProjectID, d.Name, string(d.Items), uint8(1), d.CreatedAt, version())
}
