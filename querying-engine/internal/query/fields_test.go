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
	got, err := (&Q{}).buckets(from, to, "day")
	if err != nil || len(got) != 7 || !got[0].Equal(time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("day buckets: %v %v", got, err)
	}
	// Weeks start on Monday (matches ClickHouse toStartOfWeek(ts, 1)). 2026-12-02 is a Wednesday.
	if w := bucketStart(time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC), "week", time.UTC); w.Weekday() != time.Monday || w.Day() != 30 {
		t.Fatalf("week start: %v", w)
	}
	if m := bucketStart(time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC), "month", time.UTC); m.Day() != 1 || m.Month() != 12 {
		t.Fatalf("month start: %v", m)
	}
	if _, err := (&Q{}).buckets(from, from.AddDate(5, 0, 0), "hour"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected range-too-large error, got %v", err)
	}
}

func TestMinuteBucketsAndPointCap(t *testing.T) {
	from := time.Date(2026, 12, 12, 0, 0, 30, 0, time.UTC)
	b, err := (&Q{}).buckets(from, from.Add(24*time.Hour), "minute")
	if err != nil {
		t.Fatal(err)
	}
	// 00:00 through 00:00 the next day: the partial first minute and the last half minute both count.
	if len(b) != 1441 || !b[0].Equal(from.Truncate(time.Minute)) || !b[1].Equal(b[0].Add(time.Minute)) {
		t.Fatalf("minute buckets over a day = %d, first %v", len(b), b[0])
	}
	if _, err := (&Q{}).buckets(from, from.Add(48*time.Hour), "minute"); err == nil {
		t.Error("two days by the minute is over the point cap and should be refused")
	}
	if _, err := (&Q{}).buckets(from, from.AddDate(0, 6, 0), "day"); err != nil {
		t.Errorf("six months by day: %v", err)
	}
	if s, _ := (&Q{}).bucketSQL("minute"); s != "toStartOfMinute(ts, 'UTC')" {
		t.Errorf("minute bucket SQL = %q", s)
	}
}

func TestBucketsInProjectTimeZone(t *testing.T) {
	ist, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Skip("no tzdata")
	}
	q := &Q{Loc: ist}
	// 2026-12-10 20:00 UTC is 11 Dec 01:30 in India: its day starts at 10 Dec 18:30 UTC.
	from := time.Date(2026, 12, 10, 20, 0, 0, 0, time.UTC)
	b, err := q.buckets(from, from.Add(48*time.Hour), "day")
	if err != nil || len(b) != 3 || !b[0].Equal(time.Date(2026, 12, 10, 18, 30, 0, 0, time.UTC)) {
		t.Errorf("day buckets = %v, %v", b, err)
	}
	// Hours follow the local clock (half-hour offset).
	h, _ := q.buckets(from, from.Add(2*time.Hour), "hour")
	if len(h) != 3 || !h[0].Equal(time.Date(2026, 12, 10, 19, 30, 0, 0, time.UTC)) {
		t.Errorf("hour buckets = %v", h)
	}
	w := bucketStart(from, "week", ist)
	if w.Weekday() != time.Monday || w.Format("2006-01-02 15:04") != "2026-12-07 00:00" {
		t.Errorf("week start = %v", w)
	}
	if s, _ := q.bucketSQL("week"); s != "toDateTime(toStartOfWeek(ts, 1, 'Asia/Kolkata'), 'Asia/Kolkata')" {
		t.Errorf("week SQL = %s", s)
	}
}

func TestGroupFieldsAndPlural(t *testing.T) {
	for in, want := range map[string]string{"company": "companies", "team": "teams", "branch": "branches", "key": "keys", "workspace": "workspaces"} {
		if got := Plural(in); got != want {
			t.Errorf("Plural(%q) = %q, want %q", in, got, want)
		}
	}
	if expr, args, err := stringExpr("group.company"); err != nil || expr != "groups[?]" || args[0] != "company" {
		t.Errorf("group.company = %q %v %v", expr, args, err)
	}
	if expr, args, err := stringExpr("group.company.plan"); err != nil || expr != "gprops[?]" || args[0] != "plan" {
		t.Errorf("group.company.plan = %q %v %v", expr, args, err)
	}
	for _, bad := range []string{"group.", "group.Company", "group.company.bad key!"} {
		if _, _, err := stringExpr(bad); err == nil {
			t.Errorf("%q should be invalid", bad)
		}
	}
}
