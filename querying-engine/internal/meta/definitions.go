package meta

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Definition documents an event or property name: a description, whether to hide it from pickers, and (events)
// the name it was merged into.
type Definition struct {
	Kind        string    `json:"kind"` // event | property
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Hidden      bool      `json:"hidden"`
	MergedInto  string    `json:"merged_into,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ErrInvalid is a rejected change (the message says why).
var ErrInvalid = errors.New("invalid")

const maxDescription = 1000

func (s *Store) Definitions(ctx context.Context, projectID string) ([]Definition, error) {
	rows, err := s.db.Query(ctx, `SELECT kind, name, description, hidden, merged_into, updated_at FROM definitions WHERE project_id = $1 ORDER BY kind, name`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Definition{}
	for rows.Next() {
		var d Definition
		if err := rows.Scan(&d.Kind, &d.Name, &d.Description, &d.Hidden, &d.MergedInto, &d.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SetDefinition saves a definition; one with nothing set is removed. Merges may not chain or loop: an event
// can't be merged into one that is itself merged, nor can others be merged into an event being merged away.
func (s *Store) SetDefinition(ctx context.Context, projectID, userID string, d Definition) error {
	d.Name = strings.TrimSpace(d.Name)
	d.MergedInto = strings.TrimSpace(d.MergedInto)
	d.Description = strings.TrimSpace(d.Description)
	switch {
	case d.Kind != "event" && d.Kind != "property":
		return fmt.Errorf("%w: kind must be event or property", ErrInvalid)
	case d.Name == "" || len(d.Name) > 200:
		return fmt.Errorf("%w: name is required (at most 200 characters)", ErrInvalid)
	case len(d.Description) > maxDescription:
		return fmt.Errorf("%w: description is at most %d characters", ErrInvalid, maxDescription)
	case d.Kind == "property" && d.MergedInto != "":
		return fmt.Errorf("%w: only events can be merged", ErrInvalid)
	case d.MergedInto == d.Name:
		return fmt.Errorf("%w: an event can't be merged into itself", ErrInvalid)
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// Serialise merge changes per project so two edits can't build a loop between them.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7461003, hashtext($1))`, projectID); err != nil {
		return err
	}
	if d.MergedInto != "" {
		var targetMerged string
		err := tx.QueryRow(ctx, `SELECT merged_into FROM definitions WHERE project_id = $1 AND kind = 'event' AND name = $2`, projectID, d.MergedInto).Scan(&targetMerged)
		if err == nil && targetMerged != "" {
			return fmt.Errorf("%w: %q is itself merged into %q; merge into that instead", ErrInvalid, d.MergedInto, targetMerged)
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM definitions WHERE project_id = $1 AND kind = 'event' AND merged_into = $2`, projectID, d.Name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%w: other events are merged into %q; unmerge them first", ErrInvalid, d.Name)
		}
	}
	if d.Description == "" && !d.Hidden && d.MergedInto == "" {
		_, err = tx.Exec(ctx, `DELETE FROM definitions WHERE project_id = $1 AND kind = $2 AND name = $3`, projectID, d.Kind, d.Name)
	} else {
		var by any
		if userID != "" {
			by = userID
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO definitions (project_id, kind, name, description, hidden, merged_into, updated_by)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (project_id, kind, name) DO UPDATE SET description = $4, hidden = $5, merged_into = $6, updated_by = $7, updated_at = now()`,
			projectID, d.Kind, d.Name, d.Description, d.Hidden, d.MergedInto, by)
	}
	if err != nil {
		return notFound(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.merges, projectID)
	s.mu.Unlock()
	return nil
}

type cachedMerges struct {
	m   map[string]string
	exp time.Time
}

// Merges returns old event name -> merged name for a project (cached briefly: every report reads it).
func (s *Store) Merges(ctx context.Context, projectID string) (map[string]string, error) {
	s.mu.Lock()
	if c, ok := s.merges[projectID]; ok && time.Now().Before(c.exp) {
		s.mu.Unlock()
		return c.m, nil
	}
	s.mu.Unlock()
	rows, err := s.db.Query(ctx, `SELECT name, merged_into FROM definitions WHERE project_id = $1 AND kind = 'event' AND merged_into != ''`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var from, to string
		if err := rows.Scan(&from, &to); err != nil {
			return nil, err
		}
		m[from] = to
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.merges[projectID] = cachedMerges{m: m, exp: time.Now().Add(10 * time.Second)}
	s.mu.Unlock()
	return m, nil
}

// DeletePerson erases one person's events, identity links and properties from ClickHouse (a privacy request).
// The person is a user id or an anonymous id; every anonymous id linked to that user goes too. Returns how
// many device ids were linked. Mutations run synchronously, so this can take a while on big tables.
func (s *Store) DeletePerson(ctx context.Context, projectID, person string) (int, error) {
	if s.ch == nil {
		return 0, errors.New("no ClickHouse connection")
	}
	rows, err := s.ch.Query(ctx, `SELECT DISTINCT anon_id FROM identities WHERE project_id = ? AND user_id = ?`, projectID, person)
	if err != nil {
		return 0, err
	}
	anon := []string{person}
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			rows.Close()
			return 0, err
		}
		anon = append(anon, a)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	// Other users who signed in on one of these devices lose those events too, so their first times are redone.
	others := []string{}
	orows, err := s.ch.Query(ctx, `SELECT DISTINCT user_id FROM events
		WHERE project_id = ? AND anon_id IN ? AND user_id != '' AND user_id != ?`, projectID, anon, person)
	if err != nil {
		return 0, err
	}
	for orows.Next() {
		var u string
		if err := orows.Scan(&u); err != nil {
			orows.Close()
			return 0, err
		}
		others = append(others, u)
	}
	orows.Close()
	if err := orows.Err(); err != nil {
		return 0, err
	}
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`ALTER TABLE events DELETE WHERE project_id = ? AND (user_id = ? OR anon_id IN ?)`, []any{projectID, person, anon}},
		{`ALTER TABLE identities DELETE WHERE project_id = ? AND (user_id = ? OR anon_id IN ?)`, []any{projectID, person, anon}},
		{`ALTER TABLE person_props DELETE WHERE project_id = ? AND person IN ?`, []any{projectID, anon}},
		{`ALTER TABLE first_seen DELETE WHERE project_id = ? AND (id IN ? OR (anon = 0 AND id IN ?))`, []any{projectID, anon, others}},
	} {
		if err := s.ch.Exec(ctx, stmt.sql+` SETTINGS mutations_sync = 1`, stmt.args...); err != nil {
			return 0, err
		}
	}
	if len(others) > 0 {
		if err := s.ch.Exec(ctx, `INSERT INTO first_seen `+fmt.Sprintf(firstSeenSelect, ` WHERE project_id = ? AND user_id IN ?`), projectID, others); err != nil {
			return 0, err
		}
	}
	return len(anon) - 1, nil
}
