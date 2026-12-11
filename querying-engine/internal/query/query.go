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
