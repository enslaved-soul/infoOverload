// Package keys resolves write keys to project ids from the api_keys table in Postgres (managed by the query
// service / dashboard), merged with static keys from INGESTOR_WRITE_KEYS.
// Keys are held in memory and refreshed periodically, so the hot path never touches the database.
package keys

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	refreshEvery = 10 * time.Second
	missCooldown = 2 * time.Second // min gap between on-demand refreshes triggered by unknown keys
)

type Resolver struct {
	db     *pgxpool.Pool
	static map[string]string

	mu          sync.RWMutex
	dynamic     map[string]string
	lastRefresh time.Time
}

func NewResolver(db *pgxpool.Pool, static map[string]string) *Resolver {
	return &Resolver{db: db, static: static, dynamic: map[string]string{}}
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

// Refresh reloads the live write keys. Until the query service has created the table (first start), this fails
// and the previous set (or only the static keys) stays in use.
func (r *Resolver) Refresh(ctx context.Context) error {
	r.mu.Lock()
	r.lastRefresh = time.Now() // also rate-limits retries while the database is unavailable
	r.mu.Unlock()
	if r.db == nil {
		return nil
	}
	rows, err := r.db.Query(ctx, `SELECT key, project_id FROM api_keys WHERE kind = 'write' AND revoked_at IS NULL`)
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
