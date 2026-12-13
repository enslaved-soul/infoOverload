package api

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// The same cases as dashboard/src/range.test.ts: the two must agree.
func TestResolveRangeMatchesTheDashboard(t *testing.T) {
	ist, _ := time.LoadLocation("Asia/Kolkata")
	ny, _ := time.LoadLocation("America/New_York")
	now := time.Date(2026, 12, 13, 20, 0, 0, 0, time.UTC) // 14 Dec 01:30 in India
	for _, c := range []struct {
		r        string
		loc      *time.Location
		from, to string
	}{
		{"today", ist, "2026-12-13T18:30:00Z", "2026-12-13T20:00:00Z"},
		{"yesterday", ist, "2026-12-12T18:30:00Z", "2026-12-13T18:30:00Z"},
		{"7d", ist, "2026-12-06T18:30:00Z", "2026-12-13T20:00:00Z"},
		{"2026-12-01..2026-12-02", ist, "2026-11-30T18:30:00Z", "2026-12-02T18:30:00Z"},
		{"last:1:month", ist, "2026-11-13T18:30:00Z", "2026-12-13T20:00:00Z"},
		{"last:12:hour", ist, "2026-12-13T08:00:00Z", "2026-12-13T20:00:00Z"},
		{"2026-11-01..2026-11-01", ny, "2026-11-01T04:00:00Z", "2026-11-02T05:00:00Z"}, // 25-hour day
		{"2026-12-10..", nil, "2026-12-10T00:00:00Z", "2026-12-13T20:00:00Z"},
	} {
		from, to, err := resolveRange(c.r, now, c.loc)
		if err != nil || from.Format(time.RFC3339) != c.from || to.Format(time.RFC3339) != c.to {
			t.Errorf("%s: %s – %s (%v), want %s – %s", c.r, from.Format(time.RFC3339), to.Format(time.RFC3339), err, c.from, c.to)
		}
	}
	for _, bad := range []string{"", "8d", "last:0:day", "2026-12-10..2026-12-01", "2026-13-01..", "a..b"} {
		if _, _, err := resolveRange(bad, now, nil); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
	if _, _, err := resolveRange("last:800:day", now, nil); !errors.Is(err, errRangeTooLong) {
		t.Errorf("800 days: %v", err)
	}
}

func TestReportRequest(t *testing.T) {
	raw := json.RawMessage(`{"type":"trends","range":"30d","trends":{"series":[
		{"event":"signup","measure":"total","property":"props.amount","filters":[{"field":"","op":"eq","value":"x"},{"field":"platform","op":"set","value":""}]},
		{"event":"buy","measure":"sum","property":"props.amount","filters":[]}],
		"formula":" A/B ","filters":[{"field":"props.plan","op":"eq","value":""}],"group_by":"platform","granularity":"day","compare":true,"view":"ranking"}}`)
	q, saved, err := reportRequest(raw)
	if err != nil || saved.Range != "30d" || q.Type != "trends" || !q.Leaderboard || q.Formula != "A/B" || len(q.Filters) != 0 {
		t.Fatalf("q = %+v, saved range %q, err %v", q, saved.Range, err)
	}
	if q.Series[0].Property != "" || len(q.Series[0].Filters) != 1 || q.Series[1].Property != "props.amount" {
		t.Errorf("series = %+v", q.Series)
	}
	q, _, _ = reportRequest(json.RawMessage(`{"type":"funnel","funnel":{"steps":["a","b"],"window_days":1.5,"exclude":["","c"]}}`))
	if q.WindowSeconds != 129600 || len(q.Exclude) != 1 {
		t.Errorf("funnel = %+v", q)
	}
	if _, _, err := reportRequest(json.RawMessage(`{"type":"nope"}`)); err == nil {
		t.Error("unknown type accepted")
	}
}
