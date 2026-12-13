package meta

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Share is a read-only link to one dashboard. The token is shown once when it's made; only its hash is kept.
type Share struct {
	ID           string     `json:"id"`
	DashboardID  string     `json:"dashboard_id"`
	ProjectID    string     `json:"project_id"`
	CreatedAt    time.Time  `json:"created_at"`
	LastViewedAt *time.Time `json:"last_viewed_at"`
}

func (s *Store) CreateShare(ctx context.Context, id, dashboardID, tokenHash, userID string) (Share, error) {
	var uid any
	if userID != "" {
		uid = userID
	}
	sh := Share{ID: id, DashboardID: dashboardID}
	err := s.db.QueryRow(ctx, `
		INSERT INTO dashboard_shares (id, dashboard_id, token_hash, created_by) VALUES ($1, $2, $3, $4)
		RETURNING created_at, (SELECT project_id FROM dashboards WHERE id = $2)`, id, dashboardID, tokenHash, uid).Scan(&sh.CreatedAt, &sh.ProjectID)
	return sh, notFound(err)
}

func (s *Store) Shares(ctx context.Context, dashboardID string) ([]Share, error) {
	rows, err := s.db.Query(ctx, `
		SELECT s.id, s.dashboard_id, d.project_id, s.created_at, s.last_viewed_at
		FROM dashboard_shares s JOIN dashboards d ON d.id = s.dashboard_id
		WHERE s.dashboard_id = $1 ORDER BY s.created_at`, dashboardID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Share, error) {
		var sh Share
		err := r.Scan(&sh.ID, &sh.DashboardID, &sh.ProjectID, &sh.CreatedAt, &sh.LastViewedAt)
		return sh, err
	})
}

func (s *Store) Share(ctx context.Context, id string) (Share, error) {
	var sh Share
	err := s.db.QueryRow(ctx, `
		SELECT s.id, s.dashboard_id, d.project_id, s.created_at, s.last_viewed_at
		FROM dashboard_shares s JOIN dashboards d ON d.id = s.dashboard_id WHERE s.id = $1`, id).
		Scan(&sh.ID, &sh.DashboardID, &sh.ProjectID, &sh.CreatedAt, &sh.LastViewedAt)
	return sh, notFound(err)
}

func (s *Store) DeleteShare(ctx context.Context, id string) error {
	return exec(ctx, s.db, `DELETE FROM dashboard_shares WHERE id = $1`, id)
}

// SharedDashboard opens a share link: the dashboard it shows. It is ErrNotFound for an unknown or revoked link.
func (s *Store) SharedDashboard(ctx context.Context, tokenHash string) (Dashboard, Share, error) {
	var sh Share
	err := s.db.QueryRow(ctx, `
		UPDATE dashboard_shares SET last_viewed_at = now()
		WHERE token_hash = $1
		RETURNING id, dashboard_id, created_at, last_viewed_at`, tokenHash).Scan(&sh.ID, &sh.DashboardID, &sh.CreatedAt, &sh.LastViewedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Dashboard{}, sh, ErrNotFound
	}
	if err != nil {
		return Dashboard{}, sh, err
	}
	d, err := s.Dashboard(ctx, sh.DashboardID)
	sh.ProjectID = d.ProjectID
	return d, sh, err
}
