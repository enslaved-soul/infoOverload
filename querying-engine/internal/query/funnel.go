package query

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"
)

type FunnelSpec struct {
	Steps         []string `json:"steps"`
	WindowSeconds uint64   `json:"window_seconds"` // a person must finish within this long after step 1
	Filters       []Filter `json:"filters"`
	GroupBy       string   `json:"group_by"` // breakdown by a property of the step-1 event (or of the person)
	// Exclude removes people who did any of these events after starting the funnel and before finishing it
	// (or before the window ran out, for people who did not finish).
	Exclude []string `json:"exclude"`
}

type FunnelStep struct {
	EventName string  `json:"event_name"`
	Users     uint64  `json:"users"`
	Rate      float64 `json:"rate"` // fraction of step-1 people who reached this step
	// Time from the previous step, for people who reached this one (not set for step 1).
	MedianSeconds *float64 `json:"median_seconds,omitempty"`
	P90Seconds    *float64 `json:"p90_seconds,omitempty"`
}

type FunnelGroup struct {
	Group string       `json:"group"`
	Steps []FunnelStep `json:"steps"`
}

// FunnelPoint is conversion for the people who started the funnel in one period.
type FunnelPoint struct {
	Bucket    time.Time `json:"bucket"`
	Started   uint64    `json:"started"`
	Converted uint64    `json:"converted"` // reached the last step
	Rate      float64   `json:"rate"`
}

type FunnelResult struct {
	Steps     []FunnelStep  `json:"steps"`
	Breakdown []FunnelGroup `json:"breakdown,omitempty"`
	// Conversion by when people started (hour up to 3 days, day up to 35 days, then week).
	OverTime    []FunnelPoint `json:"over_time"`
	Granularity string        `json:"granularity"`
	// Time from step 1 to the last step, for people who converted.
	MedianSeconds *float64 `json:"median_seconds,omitempty"`
	P90Seconds    *float64 `json:"p90_seconds,omitempty"`
}

const maxExclusions = 5

func (s *FunnelSpec) normalize() error {
	if len(s.Steps) < 2 {
		return invalid("funnel needs at least 2 steps")
	}
	if len(s.Steps) > 8 {
		return invalid("funnel supports at most 8 steps")
	}
	for _, st := range s.Steps {
		if st == "" {
			return invalid("every funnel step needs an event")
		}
	}
	if s.WindowSeconds == 0 {
		s.WindowSeconds = 7 * 24 * 3600
	}
	if s.WindowSeconds > 90*24*3600 {
		return invalid("conversion window is at most 90 days")
	}
	if len(s.Exclude) > maxExclusions {
		return invalid("at most %d excluded events", maxExclusions)
	}
	for _, ex := range s.Exclude {
		if ex == "" {
			return invalid("an excluded event needs a name")
		}
		for _, st := range s.Steps {
			if ex == st {
				return invalid("%q is a step, so it cannot also be excluded", ex)
			}
		}
	}
	return nil
}

// funnelPeople returns a subquery with one row per person who started the funnel in [from, to):
//
//	person, grp (breakdown value), level (deepest step reached, via windowFunnel), t_start (ms),
//	g2..gN (ms from the previous step, -1 if not reached), gt (ms from step 1 to the last step, -1 if not reached)
//
// People who did an excluded event are left out. Step times follow each person's first step-1 event in the range
// and take the first matching event after the previous step within the window; windowFunnel (which tries every
// start) decides the step counts, so in rare cases a person counted at a step has no time for it.
func (q *Q) funnelPeople(ctx context.Context, s FunnelSpec, from, to time.Time) (string, []any, error) {
	n := len(s.Steps)
	wms := int64(s.WindowSeconds) * 1000

	conds := make([]string, n)
	var condArgs []any
	for i, name := range s.Steps {
		conds[i] = "event_name = ?"
		condArgs = append(condArgs, name)
	}
	groupExpr, gargs := "''", []any(nil)
	if s.GroupBy != "" {
		var err error
		if groupExpr, gargs, err = stringExpr(s.GroupBy); err != nil {
			return "", nil, err
		}
		// The breakdown value is taken from the person's first step-1 event.
		groupExpr = fmt.Sprintf("argMinIf(%s, ts, event_name = ?)", groupExpr)
		gargs = append(gargs, s.Steps[0])
	}
	// Step events are read up to one window past the range, so people who start near the end can still finish.
	src, sargs, err := q.source(ctx, srcOpts{
		from: from, to: to.Add(time.Duration(s.WindowSeconds) * time.Second),
		events: unique(append(append([]string{}, s.Steps...), s.Exclude...)), filters: s.Filters, fields: []string{s.GroupBy},
	})
	if err != nil {
		return "", nil, err
	}
	inner := fmt.Sprintf(`
		SELECT person, %s AS grp, windowFunnel(%d)(toDateTime(ts), %s) AS level,
		       arraySort(x -> x.1, groupArray((toUnixTimestamp64Milli(ts), event_name))) AS ev
		FROM %s
		GROUP BY person
		HAVING countIf(event_name = ? AND ts >= ? AND ts < ?) > 0`, groupExpr, s.WindowSeconds, strings.Join(conds, ", "), src)
	innerArgs := append(append(append(append([]any{}, gargs...), condArgs...), sargs...), s.Steps[0], from, to)

	// Greedy step positions in the time-sorted event array (1-based; 0 = not reached).
	cols := []string{"arrayFirstIndex(x -> x.2 = ? AND x.1 >= ? AND x.1 < ?, ev) AS p1"}
	outerArgs := []any{s.Steps[0], from.UnixMilli(), to.UnixMilli()}
	for k := 2; k <= n; k++ {
		cols = append(cols, fmt.Sprintf(
			"if(p%[1]d = 0, 0, arrayFirstIndex((x, i) -> i > p%[1]d AND x.2 = ? AND x.1 <= ev[p1].1 + ?, ev, arrayEnumerate(ev))) AS p%[2]d", k-1, k))
		outerArgs = append(outerArgs, s.Steps[k-1], wms)
	}
	for k := 2; k <= n; k++ {
		cols = append(cols, fmt.Sprintf("if(p%[1]d > 0, ev[p%[1]d].1 - ev[p%[2]d].1, -1) AS g%[1]d", k, k-1))
	}
	cols = append(cols, fmt.Sprintf("if(p%[1]d > 0, ev[p%[1]d].1 - ev[p1].1, -1) AS gt", n))
	if len(s.Exclude) > 0 {
		cols = append(cols, fmt.Sprintf(
			"arrayExists(x -> x.2 IN (%s) AND x.1 > ev[p1].1 AND x.1 < if(p%d > 0, ev[p%d].1, ev[p1].1 + ?), ev) AS excluded",
			strings.TrimSuffix(strings.Repeat("?, ", len(s.Exclude)), ", "), n, n))
		for _, ex := range s.Exclude {
			outerArgs = append(outerArgs, ex)
		}
		outerArgs = append(outerArgs, wms)
	} else {
		cols = append(cols, "0 AS excluded")
	}
	sql := fmt.Sprintf(`(
		SELECT person, grp, level, ev[p1].1 AS t_start, %s
		FROM (%s)
		WHERE level > 0 AND NOT excluded
	)`, strings.Join(cols, ",\n\t\t       "), inner)
	return sql, append(outerArgs, innerArgs...), nil
}

// Funnel counts people (identity-stitched) who did the steps in order within the window.
func (q *Q) Funnel(ctx context.Context, s FunnelSpec, from, to time.Time) (*FunnelResult, error) {
	if err := s.normalize(); err != nil {
		return nil, err
	}
	people, args, err := q.funnelPeople(ctx, s, from, to)
	if err != nil {
		return nil, err
	}
	// Conversion over time: by hour for ranges up to 3 days, by day up to 35 days, then by week.
	g, bucket := "day", "toStartOfDay(fromUnixTimestamp64Milli(t_start, 'UTC'))"
	switch span := to.Sub(from); {
	case span <= 72*time.Hour:
		g, bucket = "hour", "toStartOfHour(fromUnixTimestamp64Milli(t_start, 'UTC'))"
	case span > 35*24*time.Hour:
		g, bucket = "week", "toStartOfWeek(fromUnixTimestamp64Milli(t_start, 'UTC'), 1)"
	}
	n := len(s.Steps)
	// Time to convert (median and 90th percentile per step and overall) runs alongside the counts.
	qs := make([]string, 0, n)
	for k := 2; k <= n; k++ {
		qs = append(qs, fmt.Sprintf("quantilesIf(0.5, 0.9)(g%[1]d / 1000, g%[1]d >= 0)", k))
	}
	qs = append(qs, "quantilesIf(0.5, 0.9)(gt / 1000, gt >= 0)")
	var times [][]float64
	timesDone := make(chan error, 1)
	go func() {
		timesDone <- q.Conn.QueryRow(ctx, fmt.Sprintf("SELECT [%s] FROM %s", strings.Join(qs, ", "), people), args...).Scan(&times)
	}()

	// Over time and overall: bounded by buckets x steps, however many breakdown values there are.
	rows, err := q.Conn.Query(ctx, fmt.Sprintf(`
		SELECT toDateTime(%s, 'UTC') AS b, level, count() AS people FROM %s GROUP BY b, level`, bucket, people), args...)
	if err != nil {
		<-timesDone
		return nil, err
	}
	overall := map[uint8]uint64{}
	byBucket := map[int64][2]uint64{} // started, converted
	for rows.Next() {
		var b time.Time
		var level uint8
		var c uint64
		if err := rows.Scan(&b, &level, &c); err != nil {
			rows.Close()
			<-timesDone
			return nil, err
		}
		overall[level] += c
		v := byBucket[b.Unix()]
		v[0] += c
		if int(level) >= n {
			v[1] += c
		}
		byBucket[b.Unix()] = v
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		<-timesDone
		return nil, err
	}

	res := &FunnelResult{Steps: funnelSteps(s.Steps, overall), Granularity: g, OverTime: []FunnelPoint{}}
	all, err := buckets(from, to, g)
	if err != nil {
		<-timesDone
		return nil, err
	}
	for _, b := range all {
		v := byBucket[b.Unix()]
		p := FunnelPoint{Bucket: b, Started: v[0], Converted: v[1]}
		if v[0] > 0 {
			p.Rate = float64(v[1]) / float64(v[0])
		}
		res.OverTime = append(res.OverTime, p)
	}
	if s.GroupBy != "" {
		// The biggest groups only (by people who started), ranked in ClickHouse: a breakdown by a
		// high-cardinality property must not ship every value back.
		levels := make([]string, n)
		for k := range levels {
			levels[k] = fmt.Sprintf("countIf(level = %d)", k+1)
		}
		brows, err := q.Conn.Query(ctx, fmt.Sprintf(`
			SELECT grp, [%s] AS by_level, count() AS started FROM %s GROUP BY grp ORDER BY started DESC, grp LIMIT %d`,
			strings.Join(levels, ", "), people, maxSeries), args...)
		if err != nil {
			<-timesDone
			return nil, err
		}
		for brows.Next() {
			var grp string
			var byLevel []uint64
			var started uint64
			if err := brows.Scan(&grp, &byLevel, &started); err != nil {
				brows.Close()
				<-timesDone
				return nil, err
			}
			reached := map[uint8]uint64{}
			for k, c := range byLevel {
				reached[uint8(k+1)] = c
			}
			res.Breakdown = append(res.Breakdown, FunnelGroup{Group: groupName(grp, s.GroupBy), Steps: funnelSteps(s.Steps, reached)})
		}
		brows.Close()
		if err := brows.Err(); err != nil {
			<-timesDone
			return nil, err
		}
	}

	if err := <-timesDone; err != nil {
		return nil, err
	}
	for k := 2; k <= n && k-2 < len(times); k++ {
		res.Steps[k-1].MedianSeconds, res.Steps[k-1].P90Seconds = quantilePair(times[k-2])
	}
	if len(times) == n {
		res.MedianSeconds, res.P90Seconds = quantilePair(times[n-1])
	}
	return res, nil
}

// quantilePair turns [median, p90] into optional values (no one reached the step: NaN → unset).
func quantilePair(v []float64) (*float64, *float64) {
	if len(v) != 2 || math.IsNaN(v[0]) || math.IsNaN(v[1]) {
		return nil, nil
	}
	a, b := math.Round(v[0]), math.Round(v[1])
	return &a, &b
}

// FunnelSelection picks people out of a funnel: those who reached a step, or who reached it and went no further.
type FunnelSelection struct {
	FunnelSpec
	Step  int    `json:"step"`  // 1-based
	Mode  string `json:"mode"`  // reached | dropped
	Group string `json:"group"` // only this breakdown value (as shown in results), optional
}

func (f *FunnelSelection) normalize() error {
	if err := f.FunnelSpec.normalize(); err != nil {
		return err
	}
	if f.Step < 1 || f.Step > len(f.Steps) {
		return invalid("step must be between 1 and %d", len(f.Steps))
	}
	switch f.Mode {
	case "", "reached":
		f.Mode = "reached"
	case "dropped":
		if f.Step == len(f.Steps) {
			return invalid("nobody drops off after the last step")
		}
	default:
		return invalid("mode must be reached or dropped")
	}
	return nil
}

// funnelPersonSet compiles a selection to `SELECT person FROM ...` with its args.
func (q *Q) funnelPersonSet(ctx context.Context, f FunnelSelection, from, to time.Time) (string, []any, error) {
	if err := f.normalize(); err != nil {
		return "", nil, err
	}
	people, args, err := q.funnelPeople(ctx, f.FunnelSpec, from, to)
	if err != nil {
		return "", nil, err
	}
	cond := "level >= ?"
	if f.Mode == "dropped" {
		cond = "level = ?"
	}
	args = append(args, uint8(f.Step))
	if f.Group != "" && f.GroupBy != "" {
		g := f.Group
		if g == groupName("", f.GroupBy) {
			g = ""
		}
		cond += " AND grp = ?"
		args = append(args, g)
	}
	return fmt.Sprintf("SELECT person FROM %s WHERE %s", people, cond), args, nil
}

// funnelSteps converts "deepest step reached" counts into cumulative per-step counts and rates.
func funnelSteps(steps []string, reached map[uint8]uint64) []FunnelStep {
	cumulative := make([]uint64, len(steps))
	for level, n := range reached {
		for i := 0; i < int(level) && i < len(steps); i++ {
			cumulative[i] += n
		}
	}
	out := make([]FunnelStep, len(steps))
	for i, name := range steps {
		out[i] = FunnelStep{EventName: name, Users: cumulative[i]}
		if i == 0 {
			out[i].Rate = 1
		} else if cumulative[0] > 0 {
			out[i].Rate = float64(cumulative[i]) / float64(cumulative[0])
		}
	}
	if cumulative[0] == 0 {
		out[0].Rate = 0
	}
	return out
}

func unique(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}
