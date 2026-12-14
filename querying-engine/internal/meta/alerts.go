package meta

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Alert is a saved metric check. Definition is owned by the alerts package (what to measure, how often, and
// the condition); the store only keeps it.
type Alert struct {
	ID          string          `json:"id"`
	ProjectID   string          `json:"project_id"`
	Name        string          `json:"name"`
	Definition  json.RawMessage `json:"definition"`
	WebhookURL  string          `json:"-"`
	WebhookHint string          `json:"webhook"` // scheme and host only: the full URL is a secret (Slack tokens)
	// Emails are accounts of this installation to email when the alert fires and resolves.
	Emails []string `json:"emails"`
	// ClearWebhook removes the webhook on update (emails only from then on).
	ClearWebhook bool       `json:"-"`
	Enabled      bool       `json:"enabled"`
	State        string     `json:"state"` // ok | firing
	LastValue    *float64   `json:"last_value"`
	LastBaseline *float64   `json:"last_baseline"`
	LastError    string     `json:"last_error"`
	CheckedAt    *time.Time `json:"checked_at"`
	NextCheckAt  time.Time  `json:"next_check_at"`
	CreatedAt    time.Time  `json:"created_at"`
}

type AlertEvent struct {
	At        time.Time `json:"at"`
	State     string    `json:"state"` // firing | resolved | test
	Value     *float64  `json:"value"`
	Baseline  *float64  `json:"baseline"`
	Delivered bool      `json:"delivered"`
	Error     string    `json:"error"`
}

const alertCols = `id, project_id, name, definition::text, webhook_url, emails, enabled, state, last_value, last_baseline, last_error, checked_at, next_check_at, created_at`

func scanAlert(row pgx.Row) (Alert, error) {
	var a Alert
	var def string
	err := row.Scan(&a.ID, &a.ProjectID, &a.Name, &def, &a.WebhookURL, &a.Emails, &a.Enabled, &a.State, &a.LastValue, &a.LastBaseline, &a.LastError, &a.CheckedAt, &a.NextCheckAt, &a.CreatedAt)
	a.Definition = json.RawMessage(def)
	a.WebhookHint = hintURL(a.WebhookURL)
	return a, err
}

// hintURL keeps the scheme and host of a URL: enough to recognise it, without the token in the path.
func hintURL(u string) string {
	for i := len("https://"); i < len(u); i++ {
		if u[i] == '/' {
			return u[:i] + "/…"
		}
	}
	return u
}

func (s *Store) Alerts(ctx context.Context, projectID string) ([]Alert, error) {
	rows, err := s.db.Query(ctx, `SELECT `+alertCols+` FROM alerts WHERE project_id = $1 ORDER BY created_at`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Alert{}
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) Alert(ctx context.Context, id string) (Alert, error) {
	a, err := scanAlert(s.db.QueryRow(ctx, `SELECT `+alertCols+` FROM alerts WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

func (s *Store) CreateAlert(ctx context.Context, a Alert, createdBy string) (Alert, error) {
	var by any
	if createdBy != "" {
		by = createdBy
	}
	_, err := s.db.Exec(ctx, `
		INSERT INTO alerts (id, project_id, name, definition, webhook_url, emails, enabled, created_by)
		VALUES ($1, $2, $3, $4::jsonb, $5, $6, $7, $8)`, a.ID, a.ProjectID, a.Name, string(a.Definition), a.WebhookURL, emptyIfNil(a.Emails), a.Enabled, by)
	if err != nil {
		return a, notFound(err)
	}
	return s.Alert(ctx, a.ID)
}

// UpdateAlert changes an alert; an empty webhook keeps the current one (unless ClearWebhook) and nil emails
// keep the current recipients. Any change re-checks it soon and forgets whether it was firing.
func (s *Store) UpdateAlert(ctx context.Context, a Alert) (Alert, error) {
	tag, err := s.db.Exec(ctx, `
		UPDATE alerts SET name = $2, definition = $3::jsonb,
		       webhook_url = CASE WHEN $7 THEN '' ELSE COALESCE(NULLIF($4, ''), webhook_url) END,
		       emails = COALESCE($6, emails), enabled = $5, state = 'ok', last_error = '', next_check_at = now()
		WHERE id = $1`, a.ID, a.Name, string(a.Definition), a.WebhookURL, a.Enabled, a.Emails, a.ClearWebhook)
	if err != nil {
		return a, err
	}
	if tag.RowsAffected() == 0 {
		return a, ErrNotFound
	}
	return s.Alert(ctx, a.ID)
}

func (s *Store) DeleteAlert(ctx context.Context, id string) error {
	return exec(ctx, s.db, `DELETE FROM alerts WHERE id = $1`, id)
}

// ClaimDueAlerts takes up to limit enabled alerts that are due and pushes their next check out by lease, so
// another replica (or the next tick) doesn't run them at the same time. The checker sets the real next time.
func (s *Store) ClaimDueAlerts(ctx context.Context, limit int, lease time.Duration) ([]Alert, error) {
	rows, err := s.db.Query(ctx, `
		UPDATE alerts SET next_check_at = now() + $2::interval
		WHERE id IN (
			SELECT id FROM alerts WHERE enabled AND next_check_at <= now()
			ORDER BY next_check_at LIMIT $1 FOR UPDATE SKIP LOCKED
		)
		RETURNING `+alertCols, limit, lease.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Alert
	for rows.Next() {
		a, err := scanAlert(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// RecordAlertCheck stores the outcome of a check and when to check next.
func (s *Store) RecordAlertCheck(ctx context.Context, id, state string, value, baseline *float64, checkErr string, next time.Time) error {
	_, err := s.db.Exec(ctx, `
		UPDATE alerts SET state = $2, last_value = $3, last_baseline = $4, last_error = $5, checked_at = now(), next_check_at = $6
		WHERE id = $1`, id, state, value, baseline, checkErr, next)
	return err
}

func (s *Store) AddAlertEvent(ctx context.Context, alertID string, e AlertEvent) error {
	_, err := s.db.Exec(ctx, `
		INSERT INTO alert_events (alert_id, state, value, baseline, delivered, error) VALUES ($1, $2, $3, $4, $5, $6)`,
		alertID, e.State, e.Value, e.Baseline, e.Delivered, e.Error)
	if err != nil {
		return err
	}
	// Keep the last 100 per alert.
	_, err = s.db.Exec(ctx, `
		DELETE FROM alert_events WHERE alert_id = $1 AND id NOT IN (
			SELECT id FROM alert_events WHERE alert_id = $1 ORDER BY at DESC LIMIT 100)`, alertID)
	return err
}

func (s *Store) AlertEvents(ctx context.Context, alertID string, limit int) ([]AlertEvent, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.Query(ctx, `SELECT at, state, value, baseline, delivered, error FROM alert_events WHERE alert_id = $1 ORDER BY at DESC LIMIT $2`, alertID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AlertEvent{}
	for rows.Next() {
		var e AlertEvent
		if err := rows.Scan(&e.At, &e.State, &e.Value, &e.Baseline, &e.Delivered, &e.Error); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// emptyIfNil stores a missing list as an empty array (the columns are NOT NULL).
func emptyIfNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
