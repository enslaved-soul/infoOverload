package meta

import (
	"context"
	"fmt"
	"log"
	"time"
)

// legacyTables held app data in ClickHouse before it moved to Postgres.
var legacyTables = []string{"projects", "api_keys", "dashboards", "cohorts"}

// ImportFromClickHouse moves projects, API keys, dashboards and cohorts from the ClickHouse tables older versions
// used into Postgres, once. Rows are copied in one Postgres transaction; only after it commits and the counts
// match are the ClickHouse tables dropped, so a failure part-way leaves the old data in place for the next start.
// Revoked keys and deleted rows are not carried over. A fresh install (no such tables) is just marked as done.
func (s *Store) ImportFromClickHouse(ctx context.Context) error {
	var done bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM data_imports WHERE name = 'clickhouse_meta')`).Scan(&done); err != nil {
		return err
	}
	if done {
		return s.dropLegacy(ctx) // a previous start imported but did not get to drop the tables
	}
	present := map[string]bool{}
	rows, err := s.ch.Query(ctx, `SELECT name FROM system.tables WHERE database = currentDatabase() AND name IN ('projects', 'api_keys', 'dashboards', 'cohorts')`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		present[n] = true
	}
	rows.Close()
	if !present["projects"] {
		_, err := s.db.Exec(ctx, `INSERT INTO data_imports (name, note) VALUES ('clickhouse_meta', 'nothing to import') ON CONFLICT DO NOTHING`)
		return err
	}

	type project struct {
		id, name string
		at       time.Time
	}
	var projects []project
	prow, err := s.ch.Query(ctx, `SELECT id, name, created_at FROM projects FINAL WHERE deleted = 0`)
	if err != nil {
		return fmt.Errorf("read projects: %w", err)
	}
	for prow.Next() {
		var p project
		if err := prow.Scan(&p.id, &p.name, &p.at); err != nil {
			prow.Close()
			return err
		}
		projects = append(projects, p)
	}
	prow.Close()

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	counts := map[string]int{}
	for _, p := range projects {
		if _, err := tx.Exec(ctx, `INSERT INTO projects (id, name, created_at) VALUES ($1, $2, $3) ON CONFLICT (id) DO NOTHING`, p.id, p.name, p.at); err != nil {
			return err
		}
		counts["projects"]++
	}
	// Child rows only for projects that still exist; each copy uses the latest version of every row.
	copies := []struct {
		table, read, write string
	}{
		{"api_keys", `SELECT key, project_id, kind, name, created_at FROM api_keys FINAL WHERE revoked = 0`,
			`INSERT INTO api_keys (key, project_id, kind, name, created_at) SELECT $1, $2, $3, $4, $5 WHERE EXISTS (SELECT 1 FROM projects WHERE id = $2) ON CONFLICT (key) DO NOTHING`},
		{"dashboards", `SELECT id, project_id, name, items, created_at FROM dashboards FINAL WHERE deleted = 0`,
			`INSERT INTO dashboards (id, project_id, name, items, created_at) SELECT $1, $2, $3, $4::jsonb, $5 WHERE EXISTS (SELECT 1 FROM projects WHERE id = $2) ON CONFLICT (id) DO NOTHING`},
		{"cohorts", `SELECT id, project_id, name, definition, created_at FROM cohorts FINAL WHERE deleted = 0`,
			`INSERT INTO cohorts (id, project_id, name, definition, created_at) SELECT $1, $2, $3, $4::jsonb, $5 WHERE EXISTS (SELECT 1 FROM projects WHERE id = $2) ON CONFLICT (id) DO NOTHING`},
	}
	for _, c := range copies {
		if !present[c.table] {
			continue
		}
		rows, err := s.ch.Query(ctx, c.read)
		if err != nil {
			return fmt.Errorf("read %s: %w", c.table, err)
		}
		for rows.Next() {
			var a, b, k, n string
			var at time.Time
			if err := rows.Scan(&a, &b, &k, &n, &at); err != nil {
				rows.Close()
				return err
			}
			// Keys read (key, project, kind, name); dashboards and cohorts read (id, project, name, json).
			tag, err := tx.Exec(ctx, c.write, a, b, k, n, at)
			if err != nil {
				rows.Close()
				return fmt.Errorf("copy %s %s: %w", c.table, a, err)
			}
			counts[c.table] += int(tag.RowsAffected())
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	note := fmt.Sprintf("projects %d, api_keys %d, dashboards %d, cohorts %d", counts["projects"], counts["api_keys"], counts["dashboards"], counts["cohorts"])
	if _, err := tx.Exec(ctx, `INSERT INTO data_imports (name, note) VALUES ('clickhouse_meta', $1)`, note); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	// Check before dropping anything.
	var n int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM projects`).Scan(&n); err != nil {
		return err
	}
	if n < len(projects) {
		return fmt.Errorf("import check failed: %d projects in Postgres, %d in ClickHouse; old tables kept", n, len(projects))
	}
	log.Printf("moved app data from ClickHouse to Postgres: %s", note)
	return s.dropLegacy(ctx)
}

func (s *Store) dropLegacy(ctx context.Context) error {
	for _, t := range legacyTables {
		if err := s.ch.Exec(ctx, "DROP TABLE IF EXISTS "+t); err != nil {
			return fmt.Errorf("drop old ClickHouse table %s: %w", t, err)
		}
	}
	return nil
}
