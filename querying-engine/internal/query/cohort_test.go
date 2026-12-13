package query

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCohortValidateDefaultsAndLimits(t *testing.T) {
	d := CohortDef{Conditions: []CohortCondition{{Type: "did", Event: "purchase", Days: 30}}}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if d.Match != "all" || d.Conditions[0].Op != "gte" || d.Conditions[0].Count != 1 {
		t.Fatalf("defaults not applied: %+v", d)
	}
	bad := []CohortDef{
		{},
		{Match: "some", Conditions: []CohortCondition{{Type: "did", Days: 1}}},
		{Conditions: []CohortCondition{{Type: "did", Days: 0}}},
		{Conditions: []CohortCondition{{Type: "did", Days: 999}}},
		{Conditions: []CohortCondition{{Type: "maybe", Days: 1}}},
		{Conditions: []CohortCondition{{Type: "did", Op: "gt", Days: 1}}},
		{Conditions: []CohortCondition{{Type: "did", Days: 1, Filters: []Filter{{Field: "cohort", Op: "in", Value: "c_1"}}}}},
	}
	for i, b := range bad {
		if err := b.Validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("case %d: want ErrInvalid, got %v", i, err)
		}
	}
}

func TestMeasureSQLBindsPropertyAndRejectsUnknown(t *testing.T) {
	sql, args, err := measureSQL(Metric{Measure: "sum", Property: "props.amount"})
	if err != nil || len(args) != 2 || args[0] != "amount" {
		t.Fatalf("sum: %s %v %v", sql, args, err)
	}
	for _, m := range []Metric{
		{Measure: "sum"},                                    // no property
		{Measure: "avg", Property: "platform"},              // not a props. field
		{Measure: "sum", Property: "props.x'); DROP x; --"}, // injection attempt
		{Measure: "stddev"},                                 // unknown measure
	} {
		if _, _, err := measureSQL(m); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: want ErrInvalid, got %v", m, err)
		}
	}
}

func TestTrendsSpecNormalizesLegacyForm(t *testing.T) {
	s := TrendsSpec{Event: "app_opened", Measure: "unique_users"}
	if err := s.normalize(); err != nil {
		t.Fatal(err)
	}
	if len(s.Series) != 1 || s.Series[0].Event != "app_opened" || s.Series[0].Measure != "unique_users" || s.Granularity != "day" {
		t.Fatalf("legacy spec not converted: %+v", s)
	}
	if err := (&TrendsSpec{Series: make([]Metric, 6)}).normalize(); !errors.Is(err, ErrInvalid) {
		t.Fatal("6 metrics accepted")
	}
	if err := (&TrendsSpec{Series: make([]Metric, 2), Formula: "A / C"}).normalize(); !errors.Is(err, ErrInvalid) {
		t.Fatal("formula referencing a missing metric accepted")
	}
}

func TestReplaceTs(t *testing.T) {
	if got := replaceTs("toStartOfWeek(ts, 1)", "min(ts)"); got != "toStartOfWeek(min(ts), 1)" {
		t.Fatal(got)
	}
	if got := replaceTs("toStartOfDay(ts)", "min(ts)"); got != "toStartOfDay(min(ts))" {
		t.Fatal(got)
	}
}

// Cohort filters count toward the filter cap and have a smaller cap of their own (each embeds a subquery).
func TestCohortFilterCaps(t *testing.T) {
	q := &Q{}
	cohort := Filter{Field: "cohort", Op: "in", Value: "c_1"}
	plain := Filter{Field: "event_name", Op: "eq", Value: "x"}
	many := func(f Filter, n int) []Filter {
		out := make([]Filter, n)
		for i := range out {
			out[i] = f
		}
		return out
	}
	if _, _, err := q.filterSQL(context.Background(), many(cohort, maxCohortFilters+1)); err == nil || !strings.Contains(err.Error(), "cohort filters") {
		t.Fatalf("%d cohort filters: %v", maxCohortFilters+1, err)
	}
	mixed := append(many(plain, maxFilters), cohort)
	if _, _, err := q.filterSQL(context.Background(), mixed); err == nil || !strings.Contains(err.Error(), "at most 10 filters") {
		t.Fatalf("10 plain + 1 cohort: %v", err)
	}
	if _, _, err := q.filterSQL(context.Background(), many(plain, maxFilters)); err != nil {
		t.Fatalf("10 plain filters: %v", err)
	}
}
