package meta

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Digest posts a dashboard's numbers to a webhook every day or week, at an hour in the project's time zone.
type Digest struct {
	ID          string `json:"id"`
	DashboardID string `json:"dashboard_id"`
	ProjectID   string `json:"project_id"`
	WebhookURL  string `json:"-"` // a secret: shown only as its host
	WebhookHint string `json:"webhook"`
	// Emails are accounts of this installation the digest is emailed to.
	Emails       []string   `json:"emails"`
	ClearWebhook bool       `json:"-"`         // on update: emails only from then on
	Frequency    string     `json:"frequency"` // daily | weekly
	Hour         int        `json:"hour"`
	Weekday      int        `json:"weekday"` // weekly: 0 = Sunday
	Enabled      bool       `json:"enabled"`
	NextRunAt    time.Time  `json:"next_run_at"`
	LastRunAt    *time.Time `json:"last_run_at"`
	LastError    string     `json:"last_error"`
	CreatedAt    time.Time  `json:"created_at"`
}

const digestCols = `g.id, g.dashboard_id, d.project_id, g.webhook_url, g.emails, g.frequency, g.hour, g.weekday, g.enabled, g.next_run_at, g.last_run_at, g.last_error, g.created_at`

func scanDigest(r pgx.Row) (Digest, error) {
	var g Digest
	err := r.Scan(&g.ID, &g.DashboardID, &g.ProjectID, &g.WebhookURL, &g.Emails, &g.Frequency, &g.Hour, &g.Weekday, &g.Enabled, &g.NextRunAt, &g.LastRunAt, &g.LastError, &g.CreatedAt)
	g.WebhookHint = hintURL(g.WebhookURL)
	return g, err
}

// NextDigestRun is the first scheduled moment after now: hour:00 in loc, every day or on the weekday.
func NextDigestRun(now time.Time, frequency string, hour, weekday int, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.UTC
	}
	t := now.In(loc)
	next := time.Date(t.Year(), t.Month(), t.Day(), hour, 0, 0, 0, loc)
	for !next.After(now) || (frequency == "weekly" && int(next.Weekday()) != weekday) {
		next = time.Date(next.Year(), next.Month(), next.Day()+1, hour, 0, 0, 0, loc)
	}
	return next
}

func (s *Store) Digests(ctx context.Context, dashboardID string) ([]Digest, error) {
	rows, err := s.db.Query(ctx, `SELECT `+digestCols+` FROM digests g JOIN dashboards d ON d.id = g.dashboard_id WHERE g.dashboard_id = $1 ORDER BY g.created_at`, dashboardID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Digest, error) { return scanDigest(r) })
}

func (s *Store) Digest(ctx context.Context, id string) (Digest, error) {
	g, err := scanDigest(s.db.QueryRow(ctx, `SELECT `+digestCols+` FROM digests g JOIN dashboards d ON d.id = g.dashboard_id WHERE g.id = $1`, id))
	return g, notFound(err)
}

func (s *Store) CreateDigest(ctx context.Context, g Digest, userID string) (Digest, error) {
	var uid any
	if userID != "" {
		uid = userID
	}
	if _, err := s.db.Exec(ctx, `
		INSERT INTO digests (id, dashboard_id, webhook_url, emails, frequency, hour, weekday, enabled, next_run_at, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		g.ID, g.DashboardID, g.WebhookURL, emptyIfNil(g.Emails), g.Frequency, g.Hour, g.Weekday, g.Enabled, g.NextRunAt, uid); err != nil {
		return g, notFound(err)
	}
	return s.Digest(ctx, g.ID)
}

// UpdateDigest saves the schedule; an empty webhook keeps the stored one (unless ClearWebhook), nil emails keep
// the stored recipients.
func (s *Store) UpdateDigest(ctx context.Context, g Digest) (Digest, error) {
	if err := exec(ctx, s.db, `
		UPDATE digests SET webhook_url = CASE WHEN $9 THEN '' ELSE COALESCE(NULLIF($2, ''), webhook_url) END,
		       emails = COALESCE($8, emails), frequency = $3, hour = $4, weekday = $5,
		       enabled = $6, next_run_at = $7, last_error = ''
		WHERE id = $1`, g.ID, g.WebhookURL, g.Frequency, g.Hour, g.Weekday, g.Enabled, g.NextRunAt, g.Emails, g.ClearWebhook); err != nil {
		return g, err
	}
	return s.Digest(ctx, g.ID)
}

func (s *Store) DeleteDigest(ctx context.Context, id string) error {
	return exec(ctx, s.db, `DELETE FROM digests WHERE id = $1`, id)
}

// ClaimDueDigests takes digests that are due and pushes them out by lease so no one else sends them meanwhile.
func (s *Store) ClaimDueDigests(ctx context.Context, limit int, lease time.Duration) ([]Digest, error) {
	rows, err := s.db.Query(ctx, `
		WITH claimed AS (
			UPDATE digests SET next_run_at = now() + $2::interval
			WHERE id IN (SELECT id FROM digests WHERE enabled AND next_run_at <= now() ORDER BY next_run_at LIMIT $1 FOR UPDATE SKIP LOCKED)
			RETURNING *
		)
		SELECT `+digestCols+` FROM claimed g JOIN dashboards d ON d.id = g.dashboard_id`, limit, lease.String())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Digest, error) { return scanDigest(r) })
}

// FinishDigest records a run and schedules the next one.
func (s *Store) FinishDigest(ctx context.Context, id string, next time.Time, runErr string) error {
	_, err := s.db.Exec(ctx, `UPDATE digests SET next_run_at = $2, last_run_at = now(), last_error = $3 WHERE id = $1`, id, next, runErr)
	return err
}
