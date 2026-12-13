package query

import (
	"context"
	"fmt"
	"time"
)

// SessionsSpec reports on sessions (events sharing a session_id; identify calls aren't counted).
type SessionsSpec struct {
	Filters     []Filter `json:"filters"`
	Granularity string   `json:"granularity"`
	// EntryBy names what a session starts and ends with: "" = the event name, or a field such as props.path
	// (pages), props.utm_source or props.referring_domain (where sessions come from).
	EntryBy string `json:"entry_by"`
}

type SessionsSummary struct {
	Sessions       uint64  `json:"sessions"`
	People         uint64  `json:"people"`
	AvgSeconds     float64 `json:"avg_seconds"`
	MedianSeconds  float64 `json:"median_seconds"`
	EventsPerVisit float64 `json:"events_per_session"`
	// BounceRate is the share of sessions with a single event.
	BounceRate float64 `json:"bounce_rate"`
}

type SessionsPoint struct {
	Bucket        time.Time `json:"bucket"`
	Sessions      uint64    `json:"sessions"`
	MedianSeconds float64   `json:"median_seconds"`
	BounceRate    float64   `json:"bounce_rate"`
}

type SessionsEnd struct {
	Name       string  `json:"name"`
	Sessions   uint64  `json:"sessions"`
	BounceRate float64 `json:"bounce_rate"`
}

type SessionsResult struct {
	Summary  SessionsSummary  `json:"summary"`
	Previous *SessionsSummary `json:"previous,omitempty"`
	Points   []SessionsPoint  `json:"points"`
	Entries  []SessionsEnd    `json:"entries"`
	Exits    []SessionsEnd    `json:"exits"`
}

const sessionEnds = 10

func (q *Q) Sessions(ctx context.Context, s SessionsSpec, from, to time.Time) (*SessionsResult, error) {
	if s.Granularity == "" {
		s.Granularity = "day"
	}
	bucket, err := q.bucketSQL(s.Granularity)
	if err != nil {
		return nil, err
	}
	all, err := q.buckets(from, to, s.Granularity)
	if err != nil {
		return nil, err
	}
	sess, args, err := q.sessionRows(ctx, s, from, to)
	if err != nil {
		return nil, err
	}
	res := &SessionsResult{Points: make([]SessionsPoint, 0, len(all))}
	if res.Summary, err = q.sessionSummary(ctx, sess, args); err != nil {
		return nil, err
	}
	if prevSess, pargs, err := q.sessionRows(ctx, s, from.Add(-to.Sub(from)), from); err != nil {
		return nil, err
	} else if prev, err := q.sessionSummary(ctx, prevSess, pargs); err != nil {
		return nil, err
	} else {
		res.Previous = &prev
	}

	// Over time, by when each session started.
	rows, err := q.Conn.Query(ctx, fmt.Sprintf(`
		SELECT %s AS b, count(), quantileExact(0.5)(dur), avg(n = 1)
		FROM (SELECT *, start AS ts FROM %s) GROUP BY b`, bucket, sess), args...)
	if err != nil {
		return nil, err
	}
	byBucket := map[int64]SessionsPoint{}
	for rows.Next() {
		var p SessionsPoint
		var med float64
		if err := rows.Scan(&p.Bucket, &p.Sessions, &med, &p.BounceRate); err != nil {
			rows.Close()
			return nil, err
		}
		p.MedianSeconds = med
		byBucket[p.Bucket.Unix()] = p
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, b := range all {
		p := byBucket[b.Unix()]
		p.Bucket = b
		res.Points = append(res.Points, p)
	}

	for _, end := range []struct {
		col string
		out *[]SessionsEnd
	}{{"entry", &res.Entries}, {"exit", &res.Exits}} {
		rows, err := q.Conn.Query(ctx, fmt.Sprintf(`
			SELECT %s AS name, count() AS c, avg(n = 1) FROM %s GROUP BY name ORDER BY c DESC, name LIMIT %d`,
			end.col, sess, sessionEnds), args...)
		if err != nil {
			return nil, err
		}
		*end.out = []SessionsEnd{}
		for rows.Next() {
			var e SessionsEnd
			if err := rows.Scan(&e.Name, &e.Sessions, &e.BounceRate); err != nil {
				rows.Close()
				return nil, err
			}
			if e.Name == "" {
				e.Name = "(none)"
			}
			*end.out = append(*end.out, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// sessionRows is one row per session that started in the range: who, when, how long (seconds), how many
// events, and what it started and ended with.
func (q *Q) sessionRows(ctx context.Context, s SessionsSpec, from, to time.Time) (string, []any, error) {
	endExpr, eargs := "event_name", []any(nil)
	entry, exit, nEnd := "argMin(event_name, ts)", "argMax(event_name, ts)", 0
	if s.EntryBy != "" {
		var err error
		if endExpr, eargs, err = stringExpr(s.EntryBy); err != nil {
			return "", nil, err
		}
		entry = "argMinIf(%[1]s, ts, %[1]s != '')"
		exit = "argMaxIf(%[1]s, ts, %[1]s != '')"
		entry, exit = fmt.Sprintf(entry, endExpr), fmt.Sprintf(exit, endExpr)
		nEnd = 4 // the expression appears twice in each
	}
	// Sessions that straddle the range end are read up to a day past it, so their length is right.
	src, sargs, err := q.source(ctx, srcOpts{from: from, to: to.Add(24 * time.Hour), filters: s.Filters, fields: []string{s.EntryBy}})
	if err != nil {
		return "", nil, err
	}
	sql := fmt.Sprintf(`(
		SELECT session_id, any(person) AS person, min(ts) AS start,
		       dateDiff('millisecond', min(ts), max(ts)) / 1000 AS dur, count() AS n,
		       %[3]s AS entry, %[4]s AS exit
		FROM %[2]s
		WHERE session_id != '' AND event_type != 'identify'
		GROUP BY session_id
		HAVING start >= ? AND start < ?
	)`, endExpr, src, entry, exit)
	// By a property, a session starts with the first event that has it (the first page) and ends with the last.
	args := []any{}
	for i := 0; i < nEnd; i++ {
		args = append(args, eargs...)
	}
	args = append(append(args, sargs...), from, to)
	return sql, args, nil
}

func (q *Q) sessionSummary(ctx context.Context, sess string, args []any) (SessionsSummary, error) {
	var s SessionsSummary
	err := q.Conn.QueryRow(ctx, `
		SELECT count(), uniqExact(person), ifNotFinite(avg(dur), 0), ifNotFinite(toFloat64(quantileExact(0.5)(dur)), 0),
		       ifNotFinite(avg(n), 0), ifNotFinite(avg(n = 1), 0)
		FROM `+sess, args...).Scan(&s.Sessions, &s.People, &s.AvgSeconds, &s.MedianSeconds, &s.EventsPerVisit, &s.BounceRate)
	return s, err
}
