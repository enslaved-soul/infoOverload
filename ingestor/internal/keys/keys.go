// Package keys resolves write keys to project ids from the api_keys table (managed by the
// query service / dashboard), merged with static keys from INGESTOR_WRITE_KEYS.
// Keys are held in memory and refreshed periodically, so the hot path never touches ClickHouse.
package keys

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

const (
	refreshEvery = 10 * time.Second
	missCooldown = 2 * time.Second // min gap between on-demand refreshes triggered by unknown keys
)

type Resolver struct {
	conn   driver.Conn
	static map[string]string

	mu          sync.RWMutex
	dynamic     map[string]string
	lastRefresh time.Time
}

func NewResolver(conn driver.Conn, static map[string]string) *Resolver {
	return &Resolver{conn: conn, static: static, dynamic: map[string]string{}}
}

// EnsureSchema creates api_keys if the query service hasn't yet. Keep in sync with querying-engine/internal/meta.
func (r *Resolver) EnsureSchema(ctx context.Context) error {
	return r.conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS api_keys (
		key String, project_id String, kind LowCardinality(String), name String, revoked UInt8,
		created_at DateTime64(3, 'UTC'), version UInt64
	) ENGINE = ReplacingMergeTree(version) ORDER BY key`)
}

func (r *Resolver) Lookup(key string) (string, bool) {
	if p, ok := r.static[key]; ok {
		return p, true
	}
	r.mu.RLock()
	p, ok := r.dynamic[key]
	last := r.lastRefresh
	r.mu.RUnlock()
	if ok {
		return p, true
	}
	// Unknown key: it may have been created in the last few seconds.
	if time.Since(last) < missCooldown {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := r.Refresh(ctx); err != nil {
		return "", false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok = r.dynamic[key]
	return p, ok
}

func (r *Resolver) Refresh(ctx context.Context) error {
	rows, err := r.conn.Query(ctx, `SELECT key, project_id FROM api_keys FINAL WHERE kind = 'write' AND revoked = 0`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m := make(map[string]string)
	for rows.Next() {
		var k, p string
		if err := rows.Scan(&k, &p); err != nil {
			return err
		}
		m[k] = p
	}
	if err := rows.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	r.dynamic = m
	r.lastRefresh = time.Now()
	r.mu.Unlock()
	return nil
}

// Run refreshes keys until ctx is cancelled. On failure the last good set stays in use.
func (r *Resolver) Run(ctx context.Context) {
	t := time.NewTicker(refreshEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if err := r.Refresh(rctx); err != nil {
				log.Printf("refresh write keys: %v", err)
			}
			cancel()
		}
	}
}
