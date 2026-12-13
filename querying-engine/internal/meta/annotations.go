package meta

import (
	"context"
	"time"
)

// Annotation is a note on a project's charts at a moment in time ("v2.3 shipped").
type Annotation struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"project_id"`
	At        time.Time `json:"at"`
	Text      string    `json:"text"`
	Author    string    `json:"author"`
	CreatedAt time.Time `json:"created_at"`
}

// Annotations lists a project's notes between from and to (either may be zero for no bound), oldest first.
func (s *Store) Annotations(ctx context.Context, projectID string, from, to time.Time) ([]Annotation, error) {
	var f, t any
	if !from.IsZero() {
		f = from
	}
	if !to.IsZero() {
		t = to
	}
	rows, err := s.db.Query(ctx, `
		SELECT id, project_id, at, text, author, created_at FROM annotations
		WHERE project_id = $1 AND ($2::timestamptz IS NULL OR at >= $2) AND ($3::timestamptz IS NULL OR at < $3)
		ORDER BY at, id LIMIT 500`, projectID, f, t)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Annotation{}
	for rows.Next() {
		var a Annotation
		if err := rows.Scan(&a.ID, &a.ProjectID, &a.At, &a.Text, &a.Author, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) CreateAnnotation(ctx context.Context, a Annotation, userID string) (Annotation, error) {
	var uid any
	if userID != "" {
		uid = userID
	}
	err := s.db.QueryRow(ctx, `
		INSERT INTO annotations (id, project_id, at, text, created_by, author) VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING created_at`, a.ID, a.ProjectID, a.At, a.Text, uid, a.Author).Scan(&a.CreatedAt)
	return a, notFound(err)
}

// Annotation returns one note (for its project, to check access before deleting it).
func (s *Store) Annotation(ctx context.Context, id string) (Annotation, error) {
	var a Annotation
	err := s.db.QueryRow(ctx, `SELECT id, project_id, at, text, author, created_at FROM annotations WHERE id = $1`, id).
		Scan(&a.ID, &a.ProjectID, &a.At, &a.Text, &a.Author, &a.CreatedAt)
	return a, notFound(err)
}

func (s *Store) DeleteAnnotation(ctx context.Context, id string) error {
	return exec(ctx, s.db, `DELETE FROM annotations WHERE id = $1`, id)
}
