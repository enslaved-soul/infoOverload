package demo

import (
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 11, 15, 30, 0, 0, time.UTC)

func collect(m Model, from, to time.Time) []Event {
	var out []Event
	m.Generate(from, to, func(e Event) { out = append(out, e) })
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func TestGenerateIsDeterministicAndSplittable(t *testing.T) {
	m := DefaultModel(now.AddDate(0, 0, -20))
	from, mid, to := m.Launch.Add(-time.Second), now.Add(-37*time.Hour), now

	a, b := collect(m, from, to), collect(m, from, to)
	if len(a) == 0 || len(a) != len(b) {
		t.Fatalf("two runs differ in size: %d vs %d", len(a), len(b))
	}
	for i := range a {
		if !reflect.DeepEqual(a[i], b[i]) {
			t.Fatalf("event %d differs between runs:\n%+v\n%+v", i, a[i], b[i])
		}
	}

	// Topping up in pieces must produce exactly the same events as one pass: that is what keeps the live demo
	// free of duplicates and gaps.
	parts := append(collect(m, from, mid), collect(m, mid, to)...)
	sort.Slice(parts, func(i, j int) bool { return parts[i].ID < parts[j].ID })
	if len(parts) != len(a) {
		t.Fatalf("split windows: %d events, one window: %d", len(parts), len(a))
	}
	for i := range a {
		if !reflect.DeepEqual(a[i], parts[i]) {
			t.Fatalf("split window event %d differs: %+v vs %+v", i, parts[i], a[i])
		}
	}
	for _, e := range a {
		if !e.TS.After(from) || e.TS.After(to) {
			t.Fatalf("event outside the window: %v", e.TS)
		}
		// ClickHouse keeps milliseconds. A finer time would be stored rounded down, and the next top-up, which
		// starts after the newest stored time, would emit that event again.
		if e.TS.Nanosecond()%int(time.Millisecond) != 0 {
			t.Fatalf("event %s at %v is finer than a millisecond", e.ID, e.TS)
		}
	}

	// The live demo continues from the newest stored event, read back from ClickHouse at millisecond precision.
	// Several consecutive top-ups must not emit any event twice.
	seen := map[string]bool{}
	last := from
	for _, upTo := range []time.Time{mid.Add(-3 * time.Hour), mid, mid.Add(5 * time.Minute), to} {
		var newest time.Time
		for _, e := range collect(m, last, upTo) {
			if seen[e.ID] {
				t.Fatalf("event %s (%v) emitted again by the top-up from %v", e.ID, e.TS, last)
			}
			seen[e.ID] = true
			if e.TS.After(newest) {
				newest = e.TS
			}
		}
		if !newest.IsZero() {
			last = newest.Truncate(time.Millisecond)
		}
	}
	if len(seen) != len(a) {
		t.Errorf("top-ups emitted %d events, one pass %d", len(seen), len(a))
	}
}

func TestBehaviourRules(t *testing.T) {
	m := DefaultModel(now.AddDate(0, 0, -45))
	events := collect(m, m.Launch.Add(-time.Second), now)
	signupAt := map[string]time.Time{}
	signups := map[string]int{}
	ids := map[string]bool{}
	for _, e := range events {
		if ids[e.ID] {
			t.Fatalf("duplicate event id %s", e.ID)
		}
		ids[e.ID] = true
		if e.Name == "signup" {
			signups[e.AnonID]++
			signupAt[e.AnonID] = e.TS
			if e.UserID == "" {
				t.Fatalf("signup without a user id: %+v", e)
			}
		}
	}
	for anon, n := range signups {
		if n != 1 {
			t.Fatalf("%s signed up %d times", anon, n)
		}
	}
	purchases := 0
	for _, e := range events {
		if e.Name != "purchase" && e.Name != "checkout_started" {
			continue
		}
		purchases++
		at, ok := signupAt[e.AnonID]
		if !ok || e.TS.Before(at) || e.UserID == "" {
			t.Fatalf("%s by %s before signing up (signup %v, event %v)", e.Name, e.AnonID, at, e.TS)
		}
		if !strings.HasPrefix(e.UserID, "user_") {
			t.Fatalf("checkout without an identified user: %+v", e)
		}
	}
	if purchases == 0 || len(signups) == 0 {
		t.Fatal("no signups or purchases generated")
	}
	// Company accounts: only signed-in events count toward one, and each member announces it once, at sign-up.
	members, announced := map[string]map[string]bool{}, map[string]int{}
	for _, e := range events {
		if e.Type == "group" {
			announced[e.AnonID]++
			if len(e.Groups) != 1 || e.Groups["company"] == "" || !strings.Contains(e.Props, `"name":`) || strings.Contains(e.Props, "utm_") {
				t.Fatalf("bad group event: %+v", e)
			}
		}
		if c := e.Groups["company"]; c != "" {
			if e.UserID == "" {
				t.Fatalf("anonymous event counted toward a company: %+v", e)
			}
			if members[c] == nil {
				members[c] = map[string]bool{}
			}
			members[c][e.UserID] = true
		}
	}
	for anon, n := range announced {
		if n != 1 {
			t.Fatalf("%s joined its company %d times", anon, n)
		}
	}
	people := 0
	for _, m := range members {
		people += len(m)
	}
	if len(members) < 20 || people < 2*len(members) {
		t.Fatalf("%d companies with %d people: expected several people per company", len(members), people)
	}
	t.Logf("%d companies, %d members", len(members), people)
}

// TestShape prints the headline KPIs of the default model so its tuning can be checked, and fails if they leave
// a believable range.
func TestShape(t *testing.T) {
	m := DefaultModel(now.AddDate(0, 0, -90))
	events := collect(m, m.Launch.Add(-time.Second), now)
	dayOf := func(ts time.Time) int { return int(now.Sub(ts).Hours() / 24) } // 0 = last 24h
	active := map[int]map[string]bool{}
	first := map[string]int{}
	person := func(e Event) string { return e.AnonID }
	for _, e := range events {
		d := dayOf(e.TS)
		if active[d] == nil {
			active[d] = map[string]bool{}
		}
		active[d][person(e)] = true
		if f, ok := first[person(e)]; !ok || d > f {
			first[person(e)] = d
		}
	}
	var dau float64
	for d := 1; d <= 7; d++ {
		dau += float64(len(active[d]))
	}
	dau /= 7
	mau := map[string]bool{}
	for d := 0; d < 30; d++ {
		for p := range active[d] {
			mau[p] = true
		}
	}
	// Week-1 retention for people first seen 35-42 days ago: active again 7-13 days later.
	var cohort, back float64
	for p, f := range first {
		if f < 35 || f > 41 {
			continue
		}
		cohort++
		for d := f - 13; d <= f-7; d++ {
			if active[d][p] {
				back++
				break
			}
		}
	}
	stick, w1 := dau/float64(len(mau)), back/cohort
	perDay := float64(len(events)) / 90
	t.Logf("90 days: %d events (%.0f/day), %d people; last week avg DAU %.0f, MAU %d, stickiness %.1f%%, week-1 retention %.1f%%",
		len(events), perDay, len(first), dau, len(mau), stick*100, w1*100)
	if stick < 0.05 || stick > 0.35 || w1 < 0.15 || w1 > 0.65 || perDay < 2000 || perDay > 20000 {
		t.Errorf("model out of a believable range")
	}
}
