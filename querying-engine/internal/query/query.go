package query

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

type TimeBucket struct {
	Bucket time.Time `json:"bucket"`
	Count  uint64    `json:"count"`
}

type DAUPoint struct {
	Day time.Time `json:"day"`
	DAU uint64    `json:"dau"`
}

type FunnelStep struct {
	EventName string  `json:"event_name"`
	Users     uint64  `json:"users"`
	Rate      float64 `json:"rate"` // fraction of step-1 users who reached this step
}

// Counts returns event counts bucketed by day or hour for a project.
func Counts(ctx context.Context, conn driver.Conn, projectID, eventName, granularity string, from, to time.Time) ([]TimeBucket, error) {
	bucketExpr, err := bucketExpr(granularity)
	if err != nil {
		return nil, err
	}

	var (
		rows driver.Rows
		qerr error
	)
	if eventName == "" {
		rows, qerr = conn.Query(ctx, fmt.Sprintf(`
			SELECT %s AS bucket, count() AS c
			FROM events
			WHERE project_id = ? AND ts >= ? AND ts < ?
			GROUP BY bucket
			ORDER BY bucket
		`, bucketExpr), projectID, from, to)
	} else {
		rows, qerr = conn.Query(ctx, fmt.Sprintf(`
			SELECT %s AS bucket, count() AS c
			FROM events
			WHERE project_id = ? AND event_name = ? AND ts >= ? AND ts < ?
			GROUP BY bucket
			ORDER BY bucket
		`, bucketExpr), projectID, eventName, from, to)
	}
	if qerr != nil {
		return nil, qerr
	}
	defer rows.Close()

	var out []TimeBucket
	for rows.Next() {
		var b TimeBucket
		if err := rows.Scan(&b.Bucket, &b.Count); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// DAU returns daily active users. Identity is user_id when set, otherwise anon_id.
func DAU(ctx context.Context, conn driver.Conn, projectID string, from, to time.Time) ([]DAUPoint, error) {
	rows, err := conn.Query(ctx, `
		SELECT toStartOfDay(ts) AS day,
		       uniqExact(if(user_id != '', user_id, anon_id)) AS dau
		FROM events
		WHERE project_id = ? AND ts >= ? AND ts < ?
		GROUP BY day
		ORDER BY day
	`, projectID, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DAUPoint
	for rows.Next() {
		var p DAUPoint
		if err := rows.Scan(&p.Day, &p.DAU); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Funnel runs ClickHouse windowFunnel over the given ordered event names within windowSeconds.
func Funnel(ctx context.Context, conn driver.Conn, projectID string, steps []string, windowSeconds uint64, from, to time.Time) ([]FunnelStep, error) {
	if len(steps) < 2 {
		return nil, fmt.Errorf("funnel needs at least 2 steps")
	}
	if len(steps) > 8 {
		return nil, fmt.Errorf("funnel supports at most 8 steps")
	}

	conds := make([]string, len(steps))
	// Placeholder order follows appearance in SQL: funnel conditions, then WHERE.
	args := make([]any, 0, len(steps)+3)
	for i, name := range steps {
		conds[i] = "event_name = ?"
		args = append(args, name)
	}
	args = append(args, projectID, from, to)
	// windowFunnel returns the max step index reached (1-based) per user.
	q := fmt.Sprintf(`
		SELECT level, count() AS users
		FROM (
			SELECT
				if(user_id != '', user_id, anon_id) AS uid,
				windowFunnel(%d)(toDateTime(ts), %s) AS level
			FROM events
			WHERE project_id = ? AND ts >= ? AND ts < ?
			GROUP BY uid
		)
		WHERE level > 0
		GROUP BY level
		ORDER BY level
	`, windowSeconds, strings.Join(conds, ", "))

	rows, err := conn.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	reached := make(map[uint8]uint64)
	for rows.Next() {
		var level uint8
		var users uint64
		if err := rows.Scan(&level, &users); err != nil {
			return nil, err
		}
		reached[level] = users
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// windowFunnel counts users by the deepest step they reached.
	// Convert to cumulative: users who reached step N also reached 1..N-1.
	cumulative := make([]uint64, len(steps))
	for level, users := range reached {
		for i := 0; i < int(level) && i < len(steps); i++ {
			cumulative[i] += users
		}
	}

	out := make([]FunnelStep, len(steps))
	var base uint64
	for i, name := range steps {
		out[i] = FunnelStep{EventName: name, Users: cumulative[i]}
		if i == 0 {
			base = cumulative[i]
			out[i].Rate = 1
		} else if base > 0 {
			out[i].Rate = float64(cumulative[i]) / float64(base)
		}
	}
	return out, nil
}

func bucketExpr(granularity string) (string, error) {
	switch strings.ToLower(granularity) {
	case "", "day":
		return "toStartOfDay(ts)", nil
	case "hour":
		return "toStartOfHour(ts)", nil
	default:
		return "", fmt.Errorf("granularity must be day or hour")
	}
}
