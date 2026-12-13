package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/keys"
)

type fakePub struct{ got []event.Event }

func (p *fakePub) Publish(_ context.Context, _ string, evs []event.Event) error {
	p.got = append(p.got, evs...)
	return nil
}

type oneKey struct{}

func (oneKey) Lookup(k string) (string, bool) { return "p_1", k == "wk" }

func post(t *testing.T, h *Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	h.Register(mux)
	req := httptest.NewRequest("POST", "/v1/batch", strings.NewReader(body))
	req.Header.Set("X-Write-Key", "wk")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestTimestampsAreBounded(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	pub := &fakePub{}
	h := NewHandler(pub, oneKey{}, 0)
	h.now = func() time.Time { return now }

	rec := post(t, h, `[
		{"event_id":"ok","event_name":"a","time_stamp":"2026-12-10T00:00:00Z"},
		{"event_id":"none","event_name":"a"},
		{"event_id":"future","event_name":"a","time_stamp":"2299-01-01T00:00:00Z"},
		{"event_id":"skew","event_name":"a","time_stamp":"2026-12-13T12:03:00Z"},
		{"event_id":"old","event_name":"a","time_stamp":"1970-01-01T00:00:00Z"},
		{"event_id":"edge","event_name":"a","time_stamp":"2026-11-13T12:00:01Z"}
	]`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("X-Events-Dropped"); got != "1" {
		t.Errorf("X-Events-Dropped = %q, want 1", got)
	}
	want := map[string]time.Time{
		"ok":     time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
		"none":   now,
		"future": now,
		"skew":   time.Date(2026, 12, 13, 12, 3, 0, 0, time.UTC),
		"edge":   time.Date(2026, 11, 13, 12, 0, 1, 0, time.UTC),
	}
	if len(pub.got) != len(want) {
		t.Fatalf("published %d events, want %d", len(pub.got), len(want))
	}
	for _, ev := range pub.got {
		if !ev.TimeStamp.Equal(want[ev.EventID]) {
			t.Errorf("%s: ts %s, want %s", ev.EventID, ev.TimeStamp, want[ev.EventID])
		}
		if ev.ProjectID != "p_1" {
			t.Errorf("%s: project %q", ev.EventID, ev.ProjectID)
		}
	}
}

func TestAllTooOldIsAcceptedButNotPublished(t *testing.T) {
	pub := &fakePub{}
	h := NewHandler(pub, oneKey{}, time.Hour)
	rec := post(t, h, `[{"event_name":"a","time_stamp":"2001-01-01T00:00:00Z"}]`)
	if rec.Code != http.StatusAccepted || len(pub.got) != 0 || rec.Header().Get("X-Events-Dropped") != "1" {
		t.Fatalf("status %d, published %d, dropped %q", rec.Code, len(pub.got), rec.Header().Get("X-Events-Dropped"))
	}
}

type ruledKey struct {
	oneKey
	rule   keys.Rule
	maxAge time.Duration
}

func (r ruledKey) Rule(string) keys.Rule { return r.rule }
func (r ruledKey) MaxAge() time.Duration { return r.maxAge }

func TestProjectIngestionRules(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	batch := `[{"event_name":"a"},{"event_name":"debug_ping"},{"event_name":"b","time_stamp":"2026-12-01T00:00:00Z"}]`

	// Blocked names and the control panel's event age (7 days) are dropped; the rest goes through.
	pub := &fakePub{}
	h := NewHandler(pub, ruledKey{rule: keys.Rule{Blocked: map[string]bool{"debug_ping": true}}, maxAge: 7 * 24 * time.Hour}, 0)
	h.now = func() time.Time { return now }
	rec := post(t, h, batch)
	if rec.Code != http.StatusAccepted || len(pub.got) != 1 || pub.got[0].EventName != "a" {
		t.Fatalf("blocked: %d, published %v", rec.Code, pub.got)
	}
	if rec.Header().Get("X-Events-Dropped") != "2" || rec.Header().Get("X-Events-Blocked") != "1" {
		t.Errorf("headers %v", rec.Header())
	}

	// Paused: accepted (so SDKs don't resend) and dropped.
	pub = &fakePub{}
	h = NewHandler(pub, ruledKey{rule: keys.Rule{Paused: true}}, 0)
	if rec := post(t, h, batch); rec.Code != http.StatusAccepted || len(pub.got) != 0 || rec.Header().Get("X-Ingest-Paused") != "1" {
		t.Errorf("paused: %d, published %d", rec.Code, len(pub.got))
	}
}
