package query

import (
	"context"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

type EventInfo struct {
	Name  string `json:"name"`
	Count uint64 `json:"count"`
}

// EventNames lists the most common event names seen in the last 30 days, for the builder's pickers.
func EventNames(ctx context.Context, conn driver.Conn, projectID string) ([]EventInfo, error) {
	rows, err := conn.Query(ctx, `
		SELECT event_name, count() AS c FROM events
		WHERE project_id = ? AND ts >= now() - INTERVAL 30 DAY
		GROUP BY event_name ORDER BY c DESC LIMIT 500`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EventInfo{}
	for rows.Next() {
		var e EventInfo
		if err := rows.Scan(&e.Name, &e.Count); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// PropertyKeys samples recent events and returns the distinct property keys.
func PropertyKeys(ctx context.Context, conn driver.Conn, projectID, event string) ([]string, error) {
	q := `SELECT DISTINCT arrayJoin(JSONExtractKeys(props)) AS k FROM (
		SELECT props FROM events WHERE project_id = ? AND ts >= now() - INTERVAL 30 DAY`
	args := []any{projectID}
	if event != "" {
		q += ` AND event_name = ?`
		args = append(args, event)
	}
	q += ` LIMIT 20000) ORDER BY k LIMIT 200`
	rows, err := conn.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// PropertyValues returns the most common values of a field, for filter value suggestions.
func PropertyValues(ctx context.Context, conn driver.Conn, projectID, event, field string) ([]string, error) {
	expr, exprArgs, err := stringExpr(field)
	if err != nil {
		return nil, err
	}
	args := append([]any{}, exprArgs...)
	args = append(args, projectID)
	q := `SELECT ` + expr + ` AS v, count() AS c FROM events
		WHERE project_id = ? AND ts >= now() - INTERVAL 30 DAY`
	if event != "" {
		q += ` AND event_name = ?`
		args = append(args, event)
	}
	q += ` GROUP BY v HAVING v != '' ORDER BY c DESC LIMIT 50`
	rows, err := conn.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		var c uint64
		if err := rows.Scan(&v, &c); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
