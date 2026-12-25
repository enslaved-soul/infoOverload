package query

import (
	"context"
	"fmt"
	"time"
)

type RetentionSpec struct {
	StartEvent  string   `json:"start_event"`  // defines the cohort; "" = any event (first seen)
	ReturnEvent string   `json:"return_event"` // counts as "came back"; "" = any event
	Period      string   `json:"period"`       // day | week | month
	Periods     int      `json:"periods"`      // how many periods after the cohort period
	Mode        string   `json:"mode"`         // first_time (default) | recurring
	Filters     []Filter `json:"filters"`      // apply to the start event (and cohort membership)
}

type RetentionCohort struct {
	Cohort   time.Time `json:"cohort"`
	Size     uint64    `json:"size"`
	Retained []*uint64 `json:"retained"` // index = periods since cohort; null = period not elapsed yet
}

// Retention groups people by the period of their start event, then counts how many did the return event
// N periods later (period 0 is the cohort period itself).
//
// first_time: a person joins the cohort of the first time they EVER did the start event, and only if that
// happened inside the range (the standard "new user" retention). recurring: the first time inside the range,
// whether or not they did it before.
func (q *Q) Retention(ctx context.Context, s RetentionSpec, from, to time.Time) ([]RetentionCohort, error) {
	if s.Period == "" {
		s.Period = "day"
	}
	if s.Period != "day" && s.Period != "week" && s.Period != "month" {
		return nil, invalid("period must be day, week or month")
	}
	if s.Periods <= 0 {
		s.Periods = 7
	}
	if s.Periods > 30 {
		return nil, invalid("periods must be at most 30")
	}
	if s.Mode == "" {
		s.Mode = "first_time"
	}
	if s.Mode != "first_time" && s.Mode != "recurring" {
		return nil, invalid("mode must be first_time or recurring")
	}
	bucket, _ := q.bucketSQL(s.Period)
	if _, err := q.buckets(from, to, s.Period); err != nil {
		return nil, err
	}

	startOpts := srcOpts{from: from, to: to, events: eventList(s.StartEvent), filters: s.Filters}
	var cohortSub string
	var startArgs []any
	if s.Mode == "first_time" {
		// The true first time, from all history.
		first, args, err := q.firstTimes(ctx, startOpts)
		if err != nil {
			return nil, err
		}
		cohortSub = fmt.Sprintf(`
			SELECT person AS uid, first_ts, %s AS cohort
			FROM %s
			WHERE first_ts >= ? AND first_ts < ?`, replaceTs(bucket, "first_ts"), first)
		startArgs = args
	} else {
		startSrc, args, err := q.source(ctx, startOpts)
		if err != nil {
			return nil, err
		}
		cohortSub = fmt.Sprintf(`
			SELECT person AS uid, min(ts) AS first_ts, %s AS cohort
			FROM %s GROUP BY uid
			HAVING first_ts >= ? AND first_ts < ?`, replaceTs(bucket, "min(ts)"), startSrc)
		startArgs = args
	}
	cohortArgs := append(append([]any{}, startArgs...), from, to)

	sizes := map[int64]uint64{}
	srows, err := q.Conn.Query(ctx, `SELECT cohort, count() FROM (`+cohortSub+`) GROUP BY cohort ORDER BY cohort`, cohortArgs...)
	if err != nil {
		return nil, err
	}
	var cohorts []RetentionCohort
	for srows.Next() {
		var c RetentionCohort
		if err := srows.Scan(&c.Cohort, &c.Size); err != nil {
			srows.Close()
			return nil, err
		}
		cohorts = append(cohorts, c)
		sizes[c.Cohort.Unix()] = c.Size
	}
	srows.Close()
	if err := srows.Err(); err != nil {
		return nil, err
	}
	if len(cohorts) == 0 {
		return []RetentionCohort{}, nil
	}

	retSrc, retArgs, err := q.source(ctx, srcOpts{from: from, events: eventList(s.ReturnEvent)})
	if err != nil {
		return nil, err
	}
	rrows, err := q.Conn.Query(ctx, fmt.Sprintf(`
		SELECT c.cohort, dateDiff('%s', c.cohort, r.b) AS off, uniqExact(c.uid) AS n
		FROM (%s) AS c
		INNER JOIN (SELECT DISTINCT person AS uid, %s AS b FROM %s) AS r ON c.uid = r.uid
		WHERE off >= 0 AND off <= %d
		GROUP BY c.cohort, off`, s.Period, cohortSub, bucket, retSrc, s.Periods),
		append(cohortArgs, retArgs...)...)
	if err != nil {
		return nil, err
	}
	defer rrows.Close()
	retained := map[int64]map[int]uint64{}
	for rrows.Next() {
		var cohort time.Time
		var off int64
		var n uint64
		if err := rrows.Scan(&cohort, &off, &n); err != nil {
			return nil, err
		}
		if retained[cohort.Unix()] == nil {
			retained[cohort.Unix()] = map[int]uint64{}
		}
		retained[cohort.Unix()][int(off)] = n
	}
	if err := rrows.Err(); err != nil {
		return nil, err
	}

	now := q.now()
	for i := range cohorts {
		c := &cohorts[i]
		c.Retained = make([]*uint64, s.Periods+1)
		t := c.Cohort
		for k := 0; k <= s.Periods; k++ {
			if t.After(now) {
				break // period hasn't started yet
			}
			v := retained[c.Cohort.Unix()][k]
			c.Retained[k] = &v
			t = bucketNext(t, s.Period)
		}
	}
	return cohorts, nil
}

// replaceTs rewrites a bucket expression like toStartOfDay(ts) to apply to another expression.
func replaceTs(bucket, expr string) string {
	out := []rune{}
	for i := 0; i < len(bucket); i++ {
		if i+2 <= len(bucket) && bucket[i:i+2] == "ts" && (i == 0 || bucket[i-1] == '(') {
			out = append(out, []rune(expr)...)
			i++
			continue
		}
		out = append(out, rune(bucket[i]))
	}
	return string(out)
}

// eventList turns an optional event name into a source filter ("" = any event).
func eventList(name string) []string {
	if name == "" {
		return nil
	}
	return []string{name}
}
