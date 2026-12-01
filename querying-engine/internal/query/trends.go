package query

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

const maxSeries = 10

type TrendsSpec struct {
	Event       string   `json:"event"`   // empty = all events
	Measure     string   `json:"measure"` // total | unique_users
	Filters     []Filter `json:"filters"`
	GroupBy     string   `json:"group_by"` // column or props.<key>; empty = no breakdown
	Granularity string   `json:"granularity"`
}

type Series struct {
	Name   string       `json:"name"`
	Total  uint64       `json:"total"` // sum of buckets (not meaningful for unique_users across buckets)
	Points []TimeBucket `json:"points"`
}

type TrendsResult struct {
	Series    []Series `json:"series"`
	Truncated bool     `json:"truncated"` // breakdown had more than maxSeries values
}

func Trends(ctx context.Context, conn driver.Conn, projectID string, s TrendsSpec, from, to time.Time) (*TrendsResult, error) {
	if s.Granularity == "" {
		s.Granularity = "day"
	}
	bucket, err := bucketSQL(s.Granularity)
	if err != nil {
		return nil, err
	}
	var measure string
	switch s.Measure {
	case "", "total":
		measure = "count()"
	case "unique_users":
		measure = "uniqExact(" + identityExpr + ")"
	default:
		return nil, invalid("measure must be total or unique_users")
	}

	groupExpr, groupArgs := "''", []any(nil)
	if s.GroupBy != "" {
		if groupExpr, groupArgs, err = stringExpr(s.GroupBy); err != nil {
			return nil, err
		}
	}
	where, whereArgs, err := whereClause(s.Filters)
	if err != nil {
		return nil, err
	}
	all, err := buckets(from, to, s.Granularity)
	if err != nil {
		return nil, err
	}

	// Placeholder order: SELECT (group) → WHERE base → optional event → filters.
	args := append([]any{}, groupArgs...)
	args = append(args, projectID, from, to)
	eventSQL := ""
	if s.Event != "" {
		eventSQL = " AND event_name = ?"
		args = append(args, s.Event)
	}
	args = append(args, whereArgs...)

	rows, err := conn.Query(ctx, fmt.Sprintf(`
		SELECT %s AS bucket, %s AS grp, %s AS v
		FROM events
		WHERE project_id = ? AND ts >= ? AND ts < ?%s%s
		GROUP BY bucket, grp
		ORDER BY bucket`, bucket, groupExpr, measure, eventSQL, where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byGroup := map[string]map[int64]uint64{}
	totals := map[string]uint64{}
	for rows.Next() {
		var b time.Time
		var grp string
		var v uint64
		if err := rows.Scan(&b, &grp, &v); err != nil {
			return nil, err
		}
		if grp == "" && s.GroupBy != "" {
			grp = "(none)"
		}
		if byGroup[grp] == nil {
			byGroup[grp] = map[int64]uint64{}
		}
		byGroup[grp][b.Unix()] += v
		totals[grp] += v
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	names := make([]string, 0, len(byGroup))
	for n := range byGroup {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool {
		if totals[names[i]] != totals[names[j]] {
			return totals[names[i]] > totals[names[j]]
		}
		return names[i] < names[j]
	})
	res := &TrendsResult{Series: []Series{}}
	if len(names) > maxSeries {
		names, res.Truncated = names[:maxSeries], true
	}
	if len(names) == 0 {
		names = []string{""} // still return an empty zero-filled series
	}
	for _, n := range names {
		sr := Series{Name: n, Total: totals[n], Points: make([]TimeBucket, len(all))}
		for i, b := range all {
			sr.Points[i] = TimeBucket{Bucket: b, Count: byGroup[n][b.Unix()]}
		}
		res.Series = append(res.Series, sr)
	}
	return res, nil
}
