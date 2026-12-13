package meta

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestExpandMerged(t *testing.T) {
	merges := map[string]string{"Sign Up": "signup", "sign_up": "signup", "buy": "purchase"}
	got := ExpandMerged([]string{"signup", "page_view"}, merges)
	if want := []string{"Sign Up", "page_view", "sign_up", "signup"}; !slices.Equal(got, want) {
		t.Errorf("ExpandMerged = %v, want %v", got, want)
	}
	// Choosing a merged-away name deletes only that name: its target is a different event.
	if got := ExpandMerged([]string{"buy"}, merges); !slices.Equal(got, []string{"buy"}) {
		t.Errorf("ExpandMerged(buy) = %v", got)
	}
}

func TestDataScope(t *testing.T) {
	a, b := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	for _, sc := range []DataScope{
		{From: &b, To: &a},
		{From: &a, To: &a},
		{Events: []string{""}},
		{Events: make([]string, 101)},
	} {
		if err := sc.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: Validate = %v, want ErrInvalid", sc, err)
		}
	}
	if !(DataScope{}).Everything() || (DataScope{From: &a}).Everything() || (DataScope{Events: []string{"x"}}).Everything() {
		t.Error("Everything")
	}
	where, args := DataScope{From: &a, Events: []string{"x"}}.where("p1")
	if where != "project_id = ? AND ts >= ? AND event_name IN ?" || len(args) != 3 {
		t.Errorf("where = %q %v", where, args)
	}
	if w, _ := (DataScope{To: &b}).where("p1"); !strings.HasSuffix(w, "AND ts < ?") {
		t.Errorf("where = %q", w)
	}
	if !(DataScope{}).touchesPersonProps() || !(DataScope{Events: []string{"a", "identify"}}).touchesPersonProps() || (DataScope{Events: []string{"a"}}).touchesPersonProps() {
		t.Error("touchesPersonProps")
	}
}

func TestRetentionCutoff(t *testing.T) {
	now := time.Date(2026, 12, 13, 20, 0, 0, 0, time.UTC) // 14 Dec 01:30 in India
	if got := RetentionCutoff(now, 90, "Asia/Kolkata"); !got.Equal(time.Date(2026, 9, 14, 18, 30, 0, 0, time.UTC)) {
		t.Errorf("IST cutoff = %v", got)
	}
	if got := RetentionCutoff(now, 30, "UTC"); !got.Equal(time.Date(2026, 11, 13, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("UTC cutoff = %v", got)
	}
}

func TestNextDigestRun(t *testing.T) {
	ist, _ := time.LoadLocation("Asia/Kolkata")
	now := time.Date(2026, 12, 13, 4, 0, 0, 0, time.UTC) // Sun 13 Dec, 09:30 in India
	if got := NextDigestRun(now, "daily", 9, 0, ist); !got.Equal(time.Date(2026, 12, 14, 3, 30, 0, 0, time.UTC)) {
		t.Errorf("daily 09:00 IST = %v (09:00 has passed today, so tomorrow)", got)
	}
	if got := NextDigestRun(now, "daily", 10, 0, ist); !got.Equal(time.Date(2026, 12, 13, 4, 30, 0, 0, time.UTC)) {
		t.Errorf("daily 10:00 IST = %v", got)
	}
	if got := NextDigestRun(now, "weekly", 9, 1, ist); !got.Equal(time.Date(2026, 12, 14, 3, 30, 0, 0, time.UTC)) || got.In(ist).Weekday() != time.Monday {
		t.Errorf("weekly Monday 09:00 IST = %v", got)
	}
	if got := NextDigestRun(now, "weekly", 10, 0, ist); !got.Equal(time.Date(2026, 12, 13, 4, 30, 0, 0, time.UTC)) {
		t.Errorf("weekly Sunday 10:00 IST = %v (today)", got)
	}
}
