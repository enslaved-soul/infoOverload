package query

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestWhereClauseBindsPropertyKeysAndValues(t *testing.T) {
	sql, args, err := whereClause([]Filter{
		{Field: "props.plan_key", Op: "eq", Value: "VALUE_XYZ"},
		{Field: "props.amount_key", Op: "gt", Value: "20"},
		{Field: "platform", Op: "neq", Value: "web"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sql, "plan_key") || strings.Contains(sql, "VALUE_XYZ") || strings.Contains(sql, "amount_key") {
		t.Fatalf("user input leaked into SQL text: %s", sql)
	}
	// 3 (key bound thrice) + value, key + number, value
	if got, want := strings.Count(sql, "?"), len(args); got != want {
		t.Fatalf("placeholders=%d args=%d", got, want)
	}
	if args[3] != "VALUE_XYZ" || args[5] != 20.0 || args[6] != "web" {
		t.Fatalf("unexpected arg order: %#v", args)
	}
}

func TestWhereClauseRejectsBadInput(t *testing.T) {
	bad := []Filter{
		{Field: "props.x') ; DROP TABLE events; --", Op: "eq", Value: "a"},
		{Field: "nonexistent_column", Op: "eq", Value: "a"},
		{Field: "platform", Op: "gt", Value: "1"},    // numeric op on a column
		{Field: "props.a", Op: "gt", Value: "abc"},   // non-numeric value
		{Field: "props.a", Op: "; drop", Value: "1"}, // unknown op
	}
	for _, f := range bad {
		if _, _, err := whereClause([]Filter{f}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: expected ErrInvalid, got %v", f, err)
		}
	}
}

func TestBucketsFillRangeWithoutGaps(t *testing.T) {
	from := time.Date(2026, 11, 25, 13, 0, 0, 0, time.UTC) // mid-day start still includes that day
	to := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	got, err := buckets(from, to, "day")
	if err != nil || len(got) != 7 || !got[0].Equal(time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("day buckets: %v %v", got, err)
	}
	// Weeks start on Monday (matches ClickHouse toStartOfWeek(ts, 1)). 2026-12-02 is a Wednesday.
	if w := bucketStart(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC), "week"); w.Weekday() != time.Monday || w.Day() != 30 {
		t.Fatalf("week start: %v", w)
	}
	if m := bucketStart(time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC), "month"); m.Day() != 1 || m.Month() != 12 {
		t.Fatalf("month start: %v", m)
	}
	if _, err := buckets(from, from.AddDate(5, 0, 0), "hour"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected range-too-large error, got %v", err)
	}
}
