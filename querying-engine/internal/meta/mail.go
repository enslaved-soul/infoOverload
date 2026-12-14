package meta

import (
	"context"
	"time"
)

// The email outbox: messages wait here until the background sender delivers them (see api.RunMail).

// OutgoingEmail is a queued message.
type OutgoingEmail struct {
	ID       int64
	Kind     string
	To       string
	Subject  string
	Text     string
	HTML     string
	Attempts int
}

// EnqueueEmail queues one message.
func (s *Store) EnqueueEmail(ctx context.Context, kind, to, subject, text, html string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO emails (kind, to_addr, subject, text_body, html_body) VALUES ($1, $2, $3, $4, $5)`,
		kind, to, subject, text, html)
	return err
}

// ClaimEmails takes up to limit due messages. Claiming pushes their next attempt two minutes out, so a sender
// that dies mid-send doesn't block them for good, and other replicas skip them meanwhile.
func (s *Store) ClaimEmails(ctx context.Context, limit int) ([]OutgoingEmail, error) {
	rows, err := s.db.Query(ctx, `
		UPDATE emails SET attempts = attempts + 1, next_attempt_at = now() + interval '2 minutes'
		WHERE id IN (SELECT id FROM emails WHERE status = 'pending' AND next_attempt_at <= now()
		             ORDER BY next_attempt_at LIMIT $1 FOR UPDATE SKIP LOCKED)
		RETURNING id, kind, to_addr, subject, text_body, html_body, attempts`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutgoingEmail
	for rows.Next() {
		var e OutgoingEmail
		if err := rows.Scan(&e.ID, &e.Kind, &e.To, &e.Subject, &e.Text, &e.HTML, &e.Attempts); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// MaxEmailAttempts: after this many failures a message is marked failed.
const MaxEmailAttempts = 6

// emailBackoff is the wait before retry n (1-based): 1 min, 5 min, 30 min, 2 h, 6 h.
func emailBackoff(attempt int) time.Duration {
	steps := []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour}
	if attempt-1 < len(steps) {
		return steps[max(attempt-1, 0)]
	}
	return steps[len(steps)-1]
}

// wipeLinks clears the body of an invite or password-reset message once it is done with: the body holds a
// working sign-in link, while the database otherwise keeps only hashes of those tokens.
const wipeLinks = `text_body = CASE WHEN kind IN ('invite', 'reset') THEN '' ELSE text_body END,
	html_body = CASE WHEN kind IN ('invite', 'reset') THEN '' ELSE html_body END`

// FinishEmail records the outcome of a send.
func (s *Store) FinishEmail(ctx context.Context, e OutgoingEmail, sendErr error) error {
	if sendErr == nil {
		_, err := s.db.Exec(ctx, `UPDATE emails SET status = 'sent', sent_at = now(), last_error = '', `+wipeLinks+` WHERE id = $1`, e.ID)
		return err
	}
	msg := sendErr.Error()
	if len(msg) > 500 {
		msg = msg[:500]
	}
	status := "pending"
	if e.Attempts >= MaxEmailAttempts {
		status = "failed"
	}
	q := `UPDATE emails SET status = $2, last_error = $3, next_attempt_at = now() + make_interval(secs => $4) WHERE id = $1`
	if status == "failed" {
		q = `UPDATE emails SET status = $2, last_error = $3, next_attempt_at = now() + make_interval(secs => $4), ` + wipeLinks + ` WHERE id = $1`
	}
	_, err := s.db.Exec(ctx, q, e.ID, status, msg, emailBackoff(e.Attempts).Seconds())
	return err
}

// EmailStats summarises the outbox for the Control panel.
type EmailStats struct {
	Sent24h   int    `json:"sent_24h"`
	Pending   int    `json:"pending"`
	Failed7d  int    `json:"failed_7d"`
	LastError string `json:"last_error"`
}

func (s *Store) EmailStats(ctx context.Context) (EmailStats, error) {
	var st EmailStats
	err := s.db.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM emails WHERE status = 'sent' AND sent_at > now() - interval '1 day'),
		       (SELECT count(*) FROM emails WHERE status = 'pending'),
		       (SELECT count(*) FROM emails WHERE status = 'failed' AND created_at > now() - interval '7 days'),
		       COALESCE((SELECT last_error FROM emails WHERE last_error <> '' ORDER BY created_at DESC LIMIT 1), '')`).
		Scan(&st.Sent24h, &st.Pending, &st.Failed7d, &st.LastError)
	return st, err
}

// PruneEmails drops messages older than 30 days (they hold invite and reset links, which expire long before).
func (s *Store) PruneEmails(ctx context.Context) error {
	_, err := s.db.Exec(ctx, `DELETE FROM emails WHERE created_at < now() - interval '30 days'`)
	return err
}

// RecentResets counts password-reset links created for a user since a time (limits self-service requests).
func (s *Store) RecentResets(ctx context.Context, userID string, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `SELECT count(*) FROM invites WHERE kind = 'reset' AND user_id = $1 AND created_at > $2`, userID, since).Scan(&n)
	return n, err
}

// ActiveAccountEmails returns which of the addresses belong to enabled accounts here (email recipients must).
func (s *Store) ActiveAccountEmails(ctx context.Context, addrs []string) (map[string]bool, error) {
	norm := make([]string, len(addrs))
	for i, a := range addrs {
		norm[i] = NormalizeEmail(a)
	}
	rows, err := s.db.Query(ctx, `SELECT lower(email) FROM users WHERE lower(email) = ANY($1) AND disabled_at IS NULL`, norm)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out[e] = true
	}
	return out, rows.Err()
}
