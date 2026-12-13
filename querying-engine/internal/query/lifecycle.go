package query

import (
	"context"
	"fmt"
	"time"
)

// LifecycleSpec splits each period's active people by where they came from.
type LifecycleSpec struct {
	Events  []string `json:"events"` // what counts as active; empty = any event
	Filters []Filter `json:"filters"`
	Period  string   `json:"period"` // day | week | month
}

// LifecyclePoint: new = first time ever; returning = also active the period before; resurrected = active again
// after at least one quiet period; dormant = active the period before but not this one.
type LifecyclePoint struct {
	Bucket      time.Time `json:"bucket"`
	New         uint64    `json:"new"`
	Returning   uint64    `json:"returning"`
	Resurrected uint64    `json:"resurrected"`
	Dormant     uint64    `json:"dormant"`
}

type LifecycleResult struct {
	Period string           `json:"period"`
	Points []LifecyclePoint `json:"points"`
	// QuickRatio is (new + resurrected) / dormant over the range: above 1 the active base grows.
	QuickRatio *float64 `json:"quick_ratio,omitempty"`
}

// lifecycleSQL is the period of an event (ts), of a person's first event (min(ts)), and the period after and
// before a period value (x, p).
type lifecycleSQL struct{ bucket, first, next, prev string }

// Periods are calendar dates in the project's time zone (%[1]s is the zone literal).
var lifecyclePeriods = map[string]lifecycleSQL{
	"day":   {"toDate(ts, %[1]s)", "toDate(min(ts), %[1]s)", "x + 1", "p - 1"},
	"week":  {"toMonday(ts, %[1]s)", "toMonday(min(ts), %[1]s)", "x + 7", "p - 7"},
	"month": {"toStartOfMonth(ts, %[1]s)", "toStartOfMonth(min(ts), %[1]s)", "addMonths(x, 1)", "addMonths(p, -1)"},
}

func (q *Q) Lifecycle(ctx context.Context, s LifecycleSpec, from, to time.Time) (*LifecycleResult, error) {
	if s.Period == "" {
		s.Period = "day"
	}
	ps, ok := lifecyclePeriods[s.Period]
	if !ok {
		return nil, invalid("period must be day, week or month")
	}
	ps.bucket, ps.first = fmt.Sprintf(ps.bucket, q.tzSQL()), fmt.Sprintf(ps.first, q.tzSQL())
	all, err := q.buckets(from, to, s.Period)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, invalid("empty range")
	}
	first := all[0]
	// One period earlier too, so the first period knows who was active just before it.
	before := bucketPrev(first, s.Period)

	rng, rargs, err := q.source(ctx, srcOpts{from: before, to: to, events: s.Events, filters: s.Filters})
	if err != nil {
		return nil, err
	}
	// First-ever activity needs all history (the same definition of "active": events and filters).
	hist, hargs, err := q.source(ctx, srcOpts{to: to, events: s.Events, filters: s.Filters})
	if err != nil {
		return nil, err
	}
	sql := fmt.Sprintf(`
		SELECT p,
		       countIf(act AND fp = p) AS new,
		       countIf(act AND fp < p AND has(ps, %[1]s)) AS returning,
		       countIf(act AND fp < p AND NOT has(ps, %[1]s)) AS resurrected,
		       countIf(NOT act AND has(ps, %[1]s)) AS dormant
		FROM (
			SELECT ps, fp, p, has(ps, p) AS act
			FROM (
				SELECT a.ps AS ps, f.fp AS fp
				FROM (SELECT person, groupUniqArray(%[2]s) AS ps FROM %[3]s GROUP BY person) AS a
				INNER JOIN (SELECT person, %[4]s AS fp FROM %[5]s GROUP BY person) AS f ON a.person = f.person
			)
			ARRAY JOIN arrayDistinct(arrayConcat(ps, arrayMap(x -> %[6]s, ps))) AS p
		)
		WHERE p >= toDate(?) AND p <= toDate(?)
		GROUP BY p ORDER BY p`,
		ps.prev, ps.bucket, rng, ps.first, hist, ps.next)
	args := append(append(append([]any{}, rargs...), hargs...), first.Format("2006-01-02"), all[len(all)-1].Format("2006-01-02"))
	rows, err := q.Conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byBucket := map[string]LifecyclePoint{}
	for rows.Next() {
		var pt LifecyclePoint
		if err := rows.Scan(&pt.Bucket, &pt.New, &pt.Returning, &pt.Resurrected, &pt.Dormant); err != nil {
			return nil, err
		}
		byBucket[pt.Bucket.Format("2006-01-02")] = pt
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	res := &LifecycleResult{Period: s.Period, Points: make([]LifecyclePoint, 0, len(all))}
	var gained, lost uint64
	for _, b := range all {
		pt := byBucket[b.Format("2006-01-02")]
		pt.Bucket = b
		gained += pt.New + pt.Resurrected
		lost += pt.Dormant
		res.Points = append(res.Points, pt)
	}
	if lost > 0 {
		r := float64(gained) / float64(lost)
		res.QuickRatio = &r
	}
	return res, nil
}

func bucketPrev(t time.Time, g string) time.Time {
	switch g {
	case "week":
		return t.AddDate(0, 0, -7)
	case "month":
		return t.AddDate(0, -1, 0)
	default:
		return t.AddDate(0, 0, -1)
	}
}
