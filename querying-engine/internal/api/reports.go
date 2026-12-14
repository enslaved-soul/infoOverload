package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/enslaved-soul/infoOverload/querying-engine/internal/query"
)

// Saved reports (dashboard cards) run on the server too, for shared dashboards and scheduled digests. This is
// the dashboard's toQueryBody and range resolution (dashboard/src/api.ts, range.ts) in Go; keep them in step.

type savedReport struct {
	Type  string `json:"type"`
	Range string `json:"range"`
	Unit  string `json:"unit"` // count groups of this type instead of people

	Trends struct {
		Series      []query.Metric `json:"series"`
		Formula     string         `json:"formula"`
		Filters     []query.Filter `json:"filters"`
		GroupBy     string         `json:"group_by"`
		Granularity string         `json:"granularity"`
		Compare     bool           `json:"compare"`
		View        string         `json:"view"`
	} `json:"trends"`
	Funnel struct {
		Steps      []string       `json:"steps"`
		WindowDays float64        `json:"window_days"`
		Filters    []query.Filter `json:"filters"`
		GroupBy    string         `json:"group_by"`
		Exclude    []string       `json:"exclude"`
	} `json:"funnel"`
	Retention struct {
		StartEvent  string         `json:"start_event"`
		ReturnEvent string         `json:"return_event"`
		Period      string         `json:"period"`
		Periods     int            `json:"periods"`
		Mode        string         `json:"mode"`
		Filters     []query.Filter `json:"filters"`
	} `json:"retention"`
	Active struct {
		Events  []string       `json:"events"`
		Filters []query.Filter `json:"filters"`
		Compare bool           `json:"compare"`
	} `json:"active"`
	Flows struct {
		Event     string         `json:"event"`
		Direction string         `json:"direction"`
		Depth     int            `json:"depth"`
		Collapse  bool           `json:"collapse"`
		Within    string         `json:"within"`
		Filters   []query.Filter `json:"filters"`
	} `json:"flows"`
	Lifecycle struct {
		Events  []string       `json:"events"`
		Filters []query.Filter `json:"filters"`
		Period  string         `json:"period"`
	} `json:"lifecycle"`
	Frequency struct {
		Event   string         `json:"event"`
		Filters []query.Filter `json:"filters"`
		Measure string         `json:"measure"`
	} `json:"frequency"`
	Sessions struct {
		Filters     []query.Filter `json:"filters"`
		Granularity string         `json:"granularity"`
		EntryBy     string         `json:"entry_by"`
	} `json:"sessions"`
	Experiment struct {
		ExposureEvent   string         `json:"exposure_event"`
		VariantBy       string         `json:"variant_by"`
		ConversionEvent string         `json:"conversion_event"`
		WindowDays      int            `json:"window_days"`
		Control         string         `json:"control"`
		Filters         []query.Filter `json:"filters"`
	} `json:"experiment"`
}

var propertyMeasures = []string{"sum", "avg", "min", "max", "median", "p90", "p99"}

func validFilters(fs []query.Filter) []query.Filter {
	out := []query.Filter{}
	for _, f := range fs {
		if f.Field != "" && (f.Op == "set" || f.Op == "not_set" || f.Value != "") {
			out = append(out, f)
		}
	}
	return out
}

// reportRequest turns a saved report into the query it runs (without from/to).
func reportRequest(raw json.RawMessage) (queryRequest, savedReport, error) {
	var r savedReport
	if err := json.Unmarshal(raw, &r); err != nil {
		return queryRequest{}, r, fmt.Errorf("unreadable report: %w", err)
	}
	q := queryRequest{Type: r.Type, Unit: r.Unit}
	switch r.Type {
	case "trends":
		t := r.Trends
		q.Granularity, q.GroupBy, q.Compare = t.Granularity, t.GroupBy, t.Compare
		q.Leaderboard = t.View == "ranking" && t.GroupBy != ""
		q.Formula, q.Filters = strings.TrimSpace(t.Formula), validFilters(t.Filters)
		for _, m := range t.Series {
			m.Filters = validFilters(m.Filters)
			if !slices.Contains(propertyMeasures, m.Measure) {
				m.Property = ""
			}
			q.Series = append(q.Series, m)
		}
	case "funnel":
		f := r.Funnel
		q.Steps, q.WindowSeconds, q.Filters, q.GroupBy = f.Steps, uint64(f.WindowDays*86400), validFilters(f.Filters), f.GroupBy
		for _, e := range f.Exclude {
			if e != "" {
				q.Exclude = append(q.Exclude, e)
			}
		}
	case "retention":
		x := r.Retention
		q.StartEvent, q.ReturnEvent, q.Period, q.Periods, q.Mode, q.Filters = x.StartEvent, x.ReturnEvent, x.Period, x.Periods, x.Mode, validFilters(x.Filters)
	case "flows":
		x := r.Flows
		q.Event, q.Direction, q.Depth, q.Collapse, q.Within, q.Filters = x.Event, x.Direction, x.Depth, x.Collapse, x.Within, validFilters(x.Filters)
	case "active":
		q.Events, q.Filters, q.Compare = r.Active.Events, validFilters(r.Active.Filters), r.Active.Compare
	case "lifecycle":
		q.Events, q.Period, q.Filters = r.Lifecycle.Events, r.Lifecycle.Period, validFilters(r.Lifecycle.Filters)
	case "frequency":
		q.Event, q.Measure, q.Filters = r.Frequency.Event, r.Frequency.Measure, validFilters(r.Frequency.Filters)
	case "sessions":
		q.Granularity, q.EntryBy, q.Filters = r.Sessions.Granularity, r.Sessions.EntryBy, validFilters(r.Sessions.Filters)
	case "experiment":
		x := r.Experiment
		q.ExposureEvent, q.VariantBy, q.ConversionEvent, q.WindowDays, q.Control, q.Filters =
			x.ExposureEvent, x.VariantBy, x.ConversionEvent, x.WindowDays, x.Control, validFilters(x.Filters)
	default:
		return q, r, fmt.Errorf("unknown report type %q", r.Type)
	}
	return q, r, nil
}

var (
	presetDays  = map[string]int{"7d": 7, "14d": 14, "30d": 30, "90d": 90, "180d": 180}
	relativeRe  = regexp.MustCompile(`^last:(\d{1,4}):(hour|day|week|month)$`)
	dateRe      = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	errBadRange = errors.New("unknown time range")
)

// resolveRange is the window [from, to) a saved range covers at now, with days starting at midnight in loc.
func resolveRange(r string, now time.Time, loc *time.Location) (time.Time, time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	n := now.In(loc)
	midnight := func(t time.Time, days int) time.Time {
		return time.Date(t.Year(), t.Month(), t.Day()+days, 0, 0, 0, 0, loc)
	}
	date := func(s string) (time.Time, bool) {
		if !dateRe.MatchString(s) {
			return time.Time{}, false
		}
		t, err := time.ParseInLocation("2006-01-02", s, loc)
		return t, err == nil
	}
	from, to := time.Time{}, n
	switch {
	case r == "today":
		from = midnight(n, 0)
	case r == "yesterday":
		from, to = midnight(n, -1), midnight(n, 0)
	case r == "24h":
		from = n.Add(-24 * time.Hour)
	case presetDays[r] > 0:
		from = midnight(n, -presetDays[r])
	case relativeRe.MatchString(r):
		m := relativeRe.FindStringSubmatch(r)
		k, _ := strconv.Atoi(m[1])
		if k <= 0 {
			return from, to, errBadRange
		}
		switch m[2] {
		case "hour":
			from = n.Add(-time.Duration(k) * time.Hour)
		case "day":
			from = midnight(n, -k)
		case "week":
			from = midnight(n, -7*k)
		case "month":
			from = time.Date(n.Year(), n.Month()-time.Month(k), n.Day(), 0, 0, 0, 0, loc)
		}
	default:
		a, b, ok := strings.Cut(r, "..")
		fa, okA := date(a)
		if !ok || !okA {
			return from, to, errBadRange
		}
		from = fa
		if b != "" {
			fb, okB := date(b)
			if !okB || fb.Before(fa) {
				return from, to, errBadRange
			}
			if end := fb.AddDate(0, 0, 1); end.Before(n) {
				to = end
			}
		}
	}
	if !to.After(from) {
		to = from.Add(time.Millisecond)
	}
	if to.Sub(from) > maxRange {
		return from, to, errRangeTooLong
	}
	return from.UTC(), to.UTC(), nil
}
