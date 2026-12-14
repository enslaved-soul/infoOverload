//go:build integration

package meta

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestIntegrationEmailOutbox(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for _, to := range []string{"a@example.com", "b@example.com"} {
		if err := s.EnqueueEmail(ctx, "test", to, "Hi", "Hello", ""); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ClaimEmails(ctx, 10)
	if err != nil || len(got) != 2 || got[0].Attempts != 1 {
		t.Fatalf("claim = %+v, %v", got, err)
	}
	// Claimed messages are leased: a second claim (another replica) gets nothing.
	if again, _ := s.ClaimEmails(ctx, 10); len(again) != 0 {
		t.Errorf("claimed twice: %+v", again)
	}
	if err := s.FinishEmail(ctx, got[0], nil); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishEmail(ctx, got[1], errors.New("550 mailbox unavailable")); err != nil {
		t.Fatal(err)
	}
	st, err := s.EmailStats(ctx)
	if err != nil || st.Sent24h != 1 || st.Pending != 1 || st.LastError != "550 mailbox unavailable" {
		t.Errorf("stats = %+v, %v", st, err)
	}
	// The failed one waits a minute before the next try.
	var next time.Time
	if err := s.db.QueryRow(ctx, `SELECT next_attempt_at FROM emails WHERE id = $1`, got[1].ID).Scan(&next); err != nil || time.Until(next) < 50*time.Second {
		t.Errorf("retry at %v (%v), want about a minute out", next, err)
	}
	// After the last attempt it is marked failed.
	last := got[1]
	last.Attempts = MaxEmailAttempts
	if err := s.FinishEmail(ctx, last, errors.New("still failing")); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.EmailStats(ctx); st.Pending != 0 || st.Failed7d != 1 {
		t.Errorf("after giving up: %+v", st)
	}

	// Invite and reset messages hold a working link: their bodies are wiped once sent (or given up on). Others stay.
	for _, kind := range []string{"reset", "alert"} {
		if err := s.EnqueueEmail(ctx, kind, "c@example.com", "Subject", "link https://app.example.com/?link=secret", "<a>secret</a>"); err != nil {
			t.Fatal(err)
		}
	}
	due, err := s.ClaimEmails(ctx, 10)
	if err != nil || len(due) != 2 {
		t.Fatalf("claim = %+v, %v", due, err)
	}
	for _, e := range due {
		if err := s.FinishEmail(ctx, e, nil); err != nil {
			t.Fatal(err)
		}
		var text, html string
		if err := s.db.QueryRow(ctx, `SELECT text_body, html_body FROM emails WHERE id = $1`, e.ID).Scan(&text, &html); err != nil {
			t.Fatal(err)
		}
		if wiped := text == "" && html == ""; wiped != (e.Kind == "reset") {
			t.Errorf("%s after sending: text %q, html %q", e.Kind, text, html)
		}
	}

	// Recipients must be enabled accounts.
	u, err := s.CreateFirstOwner(ctx, "u_1", "Ada@Example.com", "Ada", "hash")
	if err != nil {
		t.Fatal(err)
	}
	ok, err := s.ActiveAccountEmails(ctx, []string{"ada@example.com", "stranger@example.com"})
	if err != nil || !ok["ada@example.com"] || ok["stranger@example.com"] {
		t.Errorf("active accounts = %v, %v", ok, err)
	}
	if n, err := s.RecentResets(ctx, u.ID, time.Now().Add(-time.Hour)); err != nil || n != 0 {
		t.Errorf("recent resets = %d, %v", n, err)
	}
}
