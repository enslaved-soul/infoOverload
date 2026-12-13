package query

import (
	"context"
	"time"
)

// ActiveSpec defines what counts as "active". Leave Events empty to count any event; product teams usually
// pick the events that mean real use (not background pings).
type ActiveSpec struct {
	Events  []string `json:"events"`
	Filters []Filter `json:"filters"`
	Compare bool     `json:"compare"`
}

type ActivePoint struct {
	Day        time.Time `json:"day"`
	DAU        uint64    `json:"dau"`        // distinct people active that day
	WAU        uint64    `json:"wau"`        // distinct people active in the 7 days ending that day
	MAU        uint64    `json:"mau"`        // distinct people active in the 30 days ending that day
	Stickiness float64   `json:"stickiness"` // DAU / MAU
	NewUsers   uint64    `json:"new_users"`  // people whose first-ever (qualifying) event was that day
}

type ActiveSummary struct {
	ActiveUsers uint64  `json:"active_users"` // distinct people active anywhere in the range
	AvgDAU      float64 `json:"avg_dau"`
	WAU         uint64  `json:"wau"` // as of the last day
	MAU         uint64  `json:"mau"` // as of the last day
	Stickiness  float64 `json:"stickiness"`
	NewUsers    uint64  `json:"new_users"`
}

type ActiveResult struct {
	Points   []ActivePoint  `json:"points"`
	Summary  ActiveSummary  `json:"summary"`
	Previous *ActiveSummary `json:"previous,omitempty"` // same-length period just before, when Compare
}

const maxActiveDays = 400

// Active computes daily, weekly and monthly active people as rolling windows, plus new people per day.
// Days are UTC.
func (q *Q) Active(ctx context.Context, s ActiveSpec, from, to time.Time) (*ActiveResult, error) {
	res, err := q.active(ctx, s, from, to)
	if err != nil {
		return nil, err
	}
	if s.Compare {
		span := to.Sub(from)
		prev, err := q.active(ctx, s, from.Add(-span), from)
		if err != nil {
			return nil, err
		}
		res.Previous = &prev.Summary
	}
	return res, nil
}

func (q *Q) active(ctx context.Context, s ActiveSpec, from, to time.Time) (*ActiveResult, error) {
	// Days are calendar dates in the project's time zone. ClickHouse returns a Date as midnight UTC, so the
	// days are keyed by their date and reported as the local midnight.
	first := bucketStart(from, "day", q.loc())
	last := bucketStart(to.Add(-time.Millisecond), "day", q.loc())
	if last.Before(first) {
		return nil, invalid("empty range")
	}
	if last.Sub(first) > maxActiveDays*24*time.Hour {
		return nil, invalid("range too long (max %d days)", maxActiveDays)
	}

	// Read 29 extra days so the first day's MAU sees its whole window.
	src, args, err := q.source(ctx, srcOpts{from: first.AddDate(0, 0, -29), to: to, events: s.Events, filters: s.Filters})
	if err != nil {
		return nil, err
	}
	// Each (person, active day) pair is fanned out to the 30 days whose trailing window contains it, then counted
	// per target day: DAU = same day, WAU = within 7 days, MAU = within 30. One pass, exact distinct counts.
	rows, err := q.Conn.Query(ctx, `
		SELECT d,
		       uniqExactIf(person, d = day) AS dau,
		       uniqExactIf(person, dateDiff('day', day, d) < 7) AS wau,
		       uniqExact(person) AS mau
		FROM (
			SELECT person, day, arrayJoin(arrayMap(i -> day + i, range(30))) AS d
			FROM (SELECT DISTINCT person, `+q.dateSQL("ts")+` AS day FROM `+src+`)
		)
		WHERE d >= toDate(?) AND d <= toDate(?)
		GROUP BY d ORDER BY d`, append(args, first.Format("2006-01-02"), last.Format("2006-01-02"))...)
	if err != nil {
		return nil, err
	}
	byDay := map[string]*ActivePoint{}
	for rows.Next() {
		p := &ActivePoint{}
		if err := rows.Scan(&p.Day, &p.DAU, &p.WAU, &p.MAU); err != nil {
			rows.Close()
			return nil, err
		}
		byDay[p.Day.UTC().Format("2006-01-02")] = p
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// New people: first qualifying event ever (all time), landing on each day of the range.
	all, aargs, err := q.source(ctx, srcOpts{events: s.Events, filters: s.Filters})
	if err != nil {
		return nil, err
	}
	nrows, err := q.Conn.Query(ctx, `
		SELECT `+q.dateSQL("f")+` AS d, count() FROM (SELECT person, min(ts) AS f FROM `+all+` GROUP BY person)
		WHERE f >= ? AND f < ? GROUP BY d`, append(aargs, from, to)...)
	if err != nil {
		return nil, err
	}
	newByDay := map[string]uint64{}
	var newTotal uint64
	for nrows.Next() {
		var d time.Time
		var n uint64
		if err := nrows.Scan(&d, &n); err != nil {
			nrows.Close()
			return nil, err
		}
		newByDay[d.UTC().Format("2006-01-02")] = n
		newTotal += n
	}
	nrows.Close()
	if err := nrows.Err(); err != nil {
		return nil, err
	}

	// Distinct people over the whole range (the honest "active users" headline).
	rng, rargs, err := q.source(ctx, srcOpts{from: from, to: to, events: s.Events, filters: s.Filters})
	if err != nil {
		return nil, err
	}
	res := &ActiveResult{Points: []ActivePoint{}}
	if err := q.Conn.QueryRow(ctx, "SELECT uniqExact(person) FROM "+rng, rargs...).Scan(&res.Summary.ActiveUsers); err != nil {
		return nil, err
	}

	var dauSum, stickSum float64
	for d := first; !d.After(last); d = d.AddDate(0, 0, 1) {
		key := d.Format("2006-01-02")
		p := ActivePoint{}
		if got := byDay[key]; got != nil {
			p = *got
		}
		p.Day = d
		p.NewUsers = newByDay[key]
		if p.MAU > 0 {
			p.Stickiness = float64(p.DAU) / float64(p.MAU)
		}
		dauSum += float64(p.DAU)
		stickSum += p.Stickiness
		res.Points = append(res.Points, p)
	}
	if n := float64(len(res.Points)); n > 0 {
		res.Summary.AvgDAU = dauSum / n
		res.Summary.Stickiness = stickSum / n
		lastP := res.Points[len(res.Points)-1]
		res.Summary.WAU, res.Summary.MAU = lastP.WAU, lastP.MAU
	}
	res.Summary.NewUsers = newTotal
	return res, nil
}
