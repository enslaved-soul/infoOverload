package meta

import (
	"context"
	"encoding/json"
)

// Settings returns the instance settings changed in the control panel (key -> JSON value).
func (s *Store) Settings(ctx context.Context) (map[string]json.RawMessage, error) {
	rows, err := s.db.Query(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var k string
		var v []byte
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// PutSettings stores settings; a nil value removes the key (back to the default).
func (s *Store) PutSettings(ctx context.Context, values map[string]any, by string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	for k, v := range values {
		if v == nil {
			if _, err := tx.Exec(ctx, `DELETE FROM settings WHERE key = $1`, k); err != nil {
				return err
			}
			continue
		}
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO settings (key, value, updated_at, updated_by) VALUES ($1, $2, now(), $3)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now(), updated_by = EXCLUDED.updated_by`, k, b, by); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
