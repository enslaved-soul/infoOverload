// Package keys resolves write keys to project ids from the api_keys table in Postgres (managed by the query
// service / dashboard), merged with static keys from INGESTOR_WRITE_KEYS.
// Keys are held in memory and refreshed periodically, so the hot path never touches the database.
package keys

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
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
	rules       map[string]Rule // project -> ingestion rules set in the dashboard
	maxAge      time.Duration   // control panel's override of the oldest accepted event (0 = configured default)
	rulesErr    bool
}

// Rule is what a project's settings say about incoming events.
type Rule struct {
	Paused  bool
	Blocked map[string]bool
}

// Rule returns a project's ingestion rule (the zero Rule when none is set).
func (r *Resolver) Rule(projectID string) Rule {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.rules[projectID]
}

// MaxAge is the oldest event age set in the control panel, or 0 to use the configured default.
func (r *Resolver) MaxAge() time.Duration {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.maxAge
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
	r.refreshRules(ctx)
	return nil
}

// refreshRules loads project ingestion rules and the event age setting. Before the query service has migrated
// the database these don't exist yet; ingestion then runs without rules.
func (r *Resolver) refreshRules(ctx context.Context) {
	rules := map[string]Rule{}
	rows, err := r.db.Query(ctx, `SELECT id, ingest_paused, blocked_events FROM projects WHERE ingest_paused OR cardinality(blocked_events) > 0`)
	if err == nil {
		for rows.Next() {
			var id string
			var paused bool
			var blocked []string
			if err = rows.Scan(&id, &paused, &blocked); err != nil {
				break
			}
			rule := Rule{Paused: paused}
			if len(blocked) > 0 {
				rule.Blocked = make(map[string]bool, len(blocked))
				for _, b := range blocked {
					rule.Blocked[b] = true
				}
			}
			rules[id] = rule
		}
		rows.Close()
		if err == nil {
			err = rows.Err()
		}
	}
	var days float64
	if err == nil {
		qerr := r.db.QueryRow(ctx, `SELECT (value #>> '{}')::float8 FROM settings WHERE key = 'ingest_max_event_age_days'`).Scan(&days)
		if qerr != nil && !errors.Is(qerr, pgx.ErrNoRows) {
			err = qerr
		}
	}
	if err != nil {
		r.mu.Lock()
		logIt := !r.rulesErr
		r.rulesErr = true
		r.mu.Unlock()
		if logIt {
			log.Printf("ingestion rules not loaded (%v); accepting events without them", err)
		}
		return
	}
	r.mu.Lock()
	r.rules, r.rulesErr = rules, false
	r.maxAge = time.Duration(days * float64(24*time.Hour))
	r.mu.Unlock()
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
