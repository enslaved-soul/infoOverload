package query

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxSeries = 10 // breakdown values per metric
	// maxGroupsFetched bounds how many breakdown values a metric loads (by size). The chart shows maxSeries;
	// the extra room keeps formulas and the previous period lined up when metrics rank groups differently.
	maxGroupsFetched = 200
	maxMetrics       = 5 // A..E
)

// Metric is one line in a trends report (Mixpanel's "A", "B", ...).
type Metric struct {
	Event    string   `json:"event"`    // "" = any event
	Measure  string   `json:"measure"`  // see measures
	Property string   `json:"property"` // props.<key>, for numeric measures (sum, avg, ...)
	Filters  []Filter `json:"filters"`  // apply to this metric only
	Label    string   `json:"label"`    // optional display name
}

// TrendsSpec is a trends report. The legacy single-metric form (event + measure) is still accepted.
type TrendsSpec struct {
	Series      []Metric `json:"series"`
	Formula     string   `json:"formula"` // e.g. "B / A * 100"; letters refer to Series
	Filters     []Filter `json:"filters"` // apply to every metric
	GroupBy     string   `json:"group_by"`
	Granularity string   `json:"granularity"`
	Compare     bool     `json:"compare"` // also return the previous period of the same length
	// Leaderboard also ranks every breakdown value of the first metric (up to maxLeaderboard), with event
	// and people counts: "which videos are watched most", beyond the top values drawn on the chart.
	Leaderboard bool `json:"leaderboard"`

	Event   string `json:"event"`   // legacy
	Measure string `json:"measure"` // legacy
}

type Point struct {
	Bucket time.Time `json:"bucket"`
	Value  float64   `json:"value"`
}

type Series struct {
	Key   string `json:"key"`   // "A".."E", or "formula"
	Label string `json:"label"` // the metric's name
	Group string `json:"group"` // breakdown value; "" without a breakdown
	Name  string `json:"name"`  // label, or "label · group"
	// Total is the headline for the whole range, computed the way the measure demands: unique users are
	// distinct across the range (not a sum of daily uniques), averages are over all events, and so on.
	Total      float64   `json:"total"`
	Points     []Point   `json:"points"`
	PrevTotal  *float64  `json:"prev_total,omitempty"`
	PrevPoints []float64 `json:"prev_points,omitempty"` // same length as Points, aligned by position
}

type TrendsResult struct {
	Series      []Series    `json:"series"`
	Truncated   bool        `json:"truncated"` // a breakdown had more than maxSeries values
	Leaderboard []LeaderRow `json:"leaderboard,omitempty"`
	LeaderMore  bool        `json:"leaderboard_more,omitempty"` // more values than maxLeaderboard
}

// LeaderRow is one breakdown value of the first metric over the whole range.
type LeaderRow struct {
	Group  string   `json:"group"`
	Value  float64  `json:"value"`  // the metric's measure (e.g. total watch time)
	Events uint64   `json:"events"` // events behind it
	People uint64   `json:"people"` // distinct people
	Prev   *float64 `json:"prev,omitempty"`
}

const maxLeaderboard = 500

// measureSQL returns the aggregate for a metric. Every measure is returned as Float64.
func measureSQL(m Metric) (string, []any, error) {
	switch m.Measure {
	case "", "total":
		return "toFloat64(count())", nil, nil
	case "unique_users":
		return "toFloat64(uniqExact(person))", nil, nil
	case "per_user": // average events per user
		return "count() / greatest(uniqExact(person), 1)", nil, nil
	case "sessions":
		return "toFloat64(uniqExactIf(session_id, session_id != ''))", nil, nil
	}
	agg := map[string]string{
		"sum": "sumIf", "avg": "avgIf", "min": "minIf", "max": "maxIf",
		"median": "quantileExactIf(0.5)", "p90": "quantileExactIf(0.9)", "p99": "quantileExactIf(0.99)",
	}[m.Measure]
	if agg == "" {
		return "", nil, invalid("unknown measure %q", m.Measure)
	}
	key, ok := strings.CutPrefix(m.Property, "props.")
	if !ok || !propKeyRe.MatchString(key) {
		return "", nil, invalid("measure %s needs a numeric property (props.<key>)", m.Measure)
	}
	// Only events that carry the property count, so a missing value is not treated as 0.
	return fmt.Sprintf("ifNotFinite(toFloat64(%s(JSONExtractFloat(props, ?), JSONHas(props, ?))), 0)", agg), []any{key, key}, nil
}

func (s *TrendsSpec) normalize() error {
	if len(s.Series) == 0 {
		s.Series = []Metric{{Event: s.Event, Measure: s.Measure}}
	}
	if len(s.Series) > maxMetrics {
		return invalid("at most %d metrics", maxMetrics)
	}
	if s.Granularity == "" {
		s.Granularity = "day"
	}
	if _, err := (&Q{}).bucketSQL(s.Granularity); err != nil {
		return err
	}
	if s.Formula != "" {
		if _, err := parseFormula(s.Formula, len(s.Series)); err != nil {
			return err
		}
	}
	return nil
}

func metricKey(i int) string { return string(rune('A' + i)) }

// metricLabel names a metric; unit is the group type being counted ("" = people).
func metricLabel(m Metric, unit string) string {
	if m.Label != "" {
		return m.Label
	}
	who, per := "users", "user"
	if unit != "" {
		who, per = Plural(strings.ReplaceAll(unit, "_", " ")), strings.ReplaceAll(unit, "_", " ")
	}
	ev := m.Event
	if ev == "" {
		ev = "All events"
	}
	switch m.Measure {
	case "unique_users":
		return ev + " · unique " + who
	case "per_user":
		return ev + " · per " + per
	case "sessions":
		return ev + " · sessions"
	case "", "total":
		return ev
	default:
		return fmt.Sprintf("%s · %s of %s", ev, m.Measure, strings.TrimPrefix(m.Property, "props."))
	}
}

// metricData is one metric's values: per group, per bucket, plus the per-group headline.
type metricData struct {
	byGroup map[string]map[int64]float64
	totals  map[string]float64
}

func (q *Q) runMetric(ctx context.Context, s TrendsSpec, m Metric, from, to time.Time) (*metricData, error) {
	measure, margs, err := measureSQL(m)
	if err != nil {
		return nil, err
	}
	bucket, _ := q.bucketSQL(s.Granularity)
	groupExpr, gargs := "''", []any(nil)
	if s.GroupBy != "" {
		if groupExpr, gargs, err = stringExpr(s.GroupBy); err != nil {
			return nil, err
		}
	}
	var events []string
	if m.Event != "" {
		events = []string{m.Event}
	}
	src, sargs, err := q.source(ctx, srcOpts{from: from, to: to, events: events, filters: append(append([]Filter{}, s.Filters...), m.Filters...), fields: []string{s.GroupBy}})
	if err != nil {
		return nil, err
	}
	d := &metricData{byGroup: map[string]map[int64]float64{}, totals: map[string]float64{}}
	head := append(append([]any{}, gargs...), margs...) // placeholders in the SELECT list come before the FROM (source)

	// The headline needs its own aggregate over the whole range: summing daily unique users or daily
	// averages gives a wrong number. With a breakdown it also picks which groups are worth fetching per
	// bucket: a breakdown by session or user id can have millions of values, only the top few are shown.
	totalsSQL := fmt.Sprintf(`SELECT %s AS grp, %s AS v FROM %s GROUP BY grp`, groupExpr, measure, src)
	if s.GroupBy != "" {
		totalsSQL += fmt.Sprintf(" ORDER BY v DESC, grp LIMIT %d", maxGroupsFetched)
	}
	trows, err := q.Conn.Query(ctx, totalsSQL, append(head, sargs...)...)
	if err != nil {
		return nil, err
	}
	var raw []string
	for trows.Next() {
		var g string
		var v float64
		if err := trows.Scan(&g, &v); err != nil {
			trows.Close()
			return nil, err
		}
		raw = append(raw, g)
		d.totals[groupName(g, s.GroupBy)] = v
	}
	trows.Close()
	if err := trows.Err(); err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return d, nil
	}

	bucketSQL := fmt.Sprintf(`SELECT %s AS bucket, %s AS grp, %s AS v FROM %s`, bucket, groupExpr, measure, src)
	args := append(head, sargs...)
	if s.GroupBy != "" {
		bucketSQL += fmt.Sprintf(" WHERE %s IN ?", groupExpr)
		args = append(append(args, gargs...), raw)
	}
	rows, err := q.Conn.Query(ctx, bucketSQL+" GROUP BY bucket, grp", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b time.Time
		var g string
		var v float64
		if err := rows.Scan(&b, &g, &v); err != nil {
			return nil, err
		}
		g = groupName(g, s.GroupBy)
		if d.byGroup[g] == nil {
			d.byGroup[g] = map[int64]float64{}
		}
		d.byGroup[g][b.Unix()] = v
	}
	return d, rows.Err()
}

func groupName(g, groupBy string) string {
	if g == "" && groupBy != "" {
		return "(none)"
	}
	return g
}

// Trends runs every metric (in parallel), then the formula, then the previous period if asked.
func (q *Q) Trends(ctx context.Context, s TrendsSpec, from, to time.Time) (*TrendsResult, error) {
	if err := s.normalize(); err != nil {
		return nil, err
	}
	all, err := q.buckets(from, to, s.Granularity)
	if err != nil {
		return nil, err
	}
	cur, err := q.runMetrics(ctx, s, from, to)
	if err != nil {
		return nil, err
	}
	var prev []*metricData
	var prevBuckets []time.Time
	if s.Compare {
		span := to.Sub(from)
		if prevBuckets, err = q.buckets(from.Add(-span), from, s.Granularity); err != nil {
			return nil, err
		}
		if prev, err = q.runMetrics(ctx, s, from.Add(-span), from); err != nil {
			return nil, err
		}
	}

	res := &TrendsResult{Series: []Series{}}
	for i, m := range s.Series {
		d := cur[i]
		groups := topGroups(d.totals, s.GroupBy != "")
		if len(groups) > maxSeries {
			groups, res.Truncated = groups[:maxSeries], true
		}
		for _, g := range groups {
			sr := buildSeries(metricKey(i), metricLabel(m, q.Unit), g, d, all)
			if prev != nil {
				attachPrev(&sr, prev[i], g, prevBuckets, len(all))
			}
			res.Series = append(res.Series, sr)
		}
	}
	if s.Formula != "" {
		f, _ := parseFormula(s.Formula, len(s.Series))
		res.Series = append(res.Series, formulaSeries(f, s, cur, prev, all, prevBuckets)...)
	}
	if s.Leaderboard && s.GroupBy != "" {
		if res.Leaderboard, res.LeaderMore, err = q.leaderboard(ctx, s, from, to); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// leaderboard ranks the first metric's breakdown values, with the previous period's value when comparing.
func (q *Q) leaderboard(ctx context.Context, s TrendsSpec, from, to time.Time) ([]LeaderRow, bool, error) {
	m := s.Series[0]
	rank := func(from, to time.Time, only []string) ([]LeaderRow, error) {
		measure, margs, err := measureSQL(m)
		if err != nil {
			return nil, err
		}
		groupExpr, gargs, err := stringExpr(s.GroupBy)
		if err != nil {
			return nil, err
		}
		var events []string
		if m.Event != "" {
			events = []string{m.Event}
		}
		src, sargs, err := q.source(ctx, srcOpts{from: from, to: to, events: events, filters: append(append([]Filter{}, s.Filters...), m.Filters...), fields: []string{s.GroupBy}})
		if err != nil {
			return nil, err
		}
		args := append(append(append([]any{}, gargs...), margs...), sargs...)
		sql := fmt.Sprintf(`SELECT %s AS grp, %s AS v, count() AS n, uniqExact(person) AS p FROM %s`, groupExpr, measure, src)
		if only != nil {
			sql += fmt.Sprintf(" WHERE %s IN ?", groupExpr)
			args = append(append(args, gargs...), only)
		}
		sql += fmt.Sprintf(" GROUP BY grp ORDER BY v DESC, grp LIMIT %d", maxLeaderboard+1)
		rows, err := q.Conn.Query(ctx, sql, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []LeaderRow
		for rows.Next() {
			var r LeaderRow
			if err := rows.Scan(&r.Group, &r.Value, &r.Events, &r.People); err != nil {
				return nil, err
			}
			out = append(out, r)
		}
		return out, rows.Err()
	}
	cur, err := rank(from, to, nil)
	if err != nil {
		return nil, false, err
	}
	more := len(cur) > maxLeaderboard
	if more {
		cur = cur[:maxLeaderboard]
	}
	if s.Compare && len(cur) > 0 {
		span := to.Sub(from)
		raw := make([]string, len(cur))
		for i, r := range cur {
			raw[i] = r.Group
		}
		prev, err := rank(from.Add(-span), from, raw)
		if err != nil {
			return nil, false, err
		}
		byGroup := map[string]float64{}
		for _, r := range prev {
			byGroup[r.Group] = r.Value
		}
		for i := range cur {
			v := byGroup[cur[i].Group]
			cur[i].Prev = &v
		}
	}
	for i := range cur {
		cur[i].Group = groupName(cur[i].Group, s.GroupBy)
	}
	return cur, more, nil
}

func (q *Q) runMetrics(ctx context.Context, s TrendsSpec, from, to time.Time) ([]*metricData, error) {
	out := make([]*metricData, len(s.Series))
	errs := make([]error, len(s.Series))
	var wg sync.WaitGroup
	for i, m := range s.Series {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i], errs[i] = q.runMetric(ctx, s, m, from, to)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// topGroups orders breakdown values by their headline, biggest first. Without a breakdown there is one group "".
func topGroups(totals map[string]float64, breakdown bool) []string {
	if !breakdown {
		return []string{""}
	}
	names := make([]string, 0, len(totals))
	for n := range totals {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		if totals[names[i]] != totals[names[j]] {
			return totals[names[i]] > totals[names[j]]
		}
		return names[i] < names[j]
	})
	return names
}

func seriesName(label, group string) string {
	if group == "" {
		return label
	}
	return label + " · " + group
}

func buildSeries(key, label, group string, d *metricData, all []time.Time) Series {
	sr := Series{Key: key, Label: label, Group: group, Name: seriesName(label, group), Total: d.totals[group], Points: make([]Point, len(all))}
	for j, b := range all {
		sr.Points[j] = Point{Bucket: b, Value: d.byGroup[group][b.Unix()]}
	}
	return sr
}

func attachPrev(sr *Series, d *metricData, group string, prevBuckets []time.Time, n int) {
	t := d.totals[group]
	sr.PrevTotal = &t
	sr.PrevPoints = make([]float64, n)
	// Align from the end: the last current bucket lines up with the last previous bucket.
	off := len(prevBuckets) - n
	for j := 0; j < n; j++ {
		if k := j + off; k >= 0 && k < len(prevBuckets) {
			sr.PrevPoints[j] = d.byGroup[group][prevBuckets[k].Unix()]
		}
	}
}

// formulaSeries evaluates the formula per bucket (and per breakdown value), and on the headlines.
func formulaSeries(f *formula, s TrendsSpec, cur, prev []*metricData, all, prevBuckets []time.Time) []Series {
	groups := topGroups(cur[0].totals, s.GroupBy != "")
	if len(groups) > maxSeries {
		groups = groups[:maxSeries]
	}
	var out []Series
	for _, g := range groups {
		vals := make([]float64, len(cur))
		sr := Series{Key: "formula", Label: "Formula: " + s.Formula, Group: g, Name: seriesName("Formula: "+s.Formula, g), Points: make([]Point, len(all))}
		for j, b := range all {
			for i, d := range cur {
				vals[i] = d.byGroup[g][b.Unix()]
			}
			sr.Points[j] = Point{Bucket: b, Value: clean(f.eval(vals))}
		}
		for i, d := range cur {
			vals[i] = d.totals[g]
		}
		sr.Total = clean(f.eval(vals))
		if prev != nil {
			for i, d := range prev {
				vals[i] = d.totals[g]
			}
			t := clean(f.eval(vals))
			sr.PrevTotal = &t
			sr.PrevPoints = make([]float64, len(all))
			off := len(prevBuckets) - len(all)
			for j := range all {
				if k := j + off; k >= 0 && k < len(prevBuckets) {
					for i, d := range prev {
						vals[i] = d.byGroup[g][prevBuckets[k].Unix()]
					}
					sr.PrevPoints[j] = clean(f.eval(vals))
				}
			}
		}
		out = append(out, sr)
	}
	return out
}

// clean turns division by zero and friends into 0 so the JSON stays valid.
func clean(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
