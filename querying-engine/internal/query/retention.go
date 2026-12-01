package query

import (
	"context"
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

type RetentionSpec struct {
	StartEvent  string `json:"start_event"`  // defines the cohort (user's first occurrence in range)
	ReturnEvent string `json:"return_event"` // counts as "came back"
	Period      string `json:"period"`       // day | week | month
	Periods     int    `json:"periods"`      // how many periods after the cohort period
}

type RetentionCohort struct {
	Cohort   time.Time `json:"cohort"`
	Size     uint64    `json:"size"`
	Retained []*uint64 `json:"retained"` // index = periods since cohort; null = period not elapsed yet
}

// Retention groups users by the period of their first StartEvent in range, then counts how
// many fired ReturnEvent N periods later. Period 0 is the cohort period itself.
func Retention(ctx context.Context, conn driver.Conn, projectID string, s RetentionSpec, from, to time.Time) ([]RetentionCohort, error) {
	if s.StartEvent == "" || s.ReturnEvent == "" {
		return nil, invalid("start_event and return_event are required")
	}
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
	bucket, _ := bucketSQL(s.Period)
	if _, err := buckets(from, to, s.Period); err != nil {
		return nil, err
	}

	cohortSub := fmt.Sprintf(`
		SELECT %s AS uid, min(%s) AS cohort
		FROM events
		WHERE project_id = ? AND event_name = ? AND ts >= ? AND ts < ?
		GROUP BY uid`, identityExpr, bucket)

	sizes := map[int64]uint64{}
	srows, err := conn.Query(ctx, `SELECT cohort, count() FROM (`+cohortSub+`) GROUP BY cohort ORDER BY cohort`,
		projectID, s.StartEvent, from, to)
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

	rrows, err := conn.Query(ctx, fmt.Sprintf(`
		SELECT c.cohort, dateDiff('%s', c.cohort, r.b) AS off, uniqExact(c.uid) AS n
		FROM (%s) AS c
		INNER JOIN (
			SELECT DISTINCT %s AS uid, %s AS b
			FROM events
			WHERE project_id = ? AND event_name = ? AND ts >= ?
		) AS r ON c.uid = r.uid
		WHERE off >= 0 AND off <= %d
		GROUP BY c.cohort, off`, s.Period, cohortSub, identityExpr, bucket, s.Periods),
		projectID, s.StartEvent, from, to, projectID, s.ReturnEvent, from)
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

	now := time.Now().UTC()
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
