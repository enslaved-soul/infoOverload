package query

import (
	"context"
	"fmt"
	"time"
)

// FrequencySpec: how often each person did something in the range, as a histogram.
type FrequencySpec struct {
	Event   string   `json:"event"` // "" = any event
	Filters []Filter `json:"filters"`
	// Measure is "days" (distinct days with the event: finds the core users who come back) or "events"
	// (how many times: finds heavy users).
	Measure string `json:"measure"`
}

// FrequencyBucket counts the people whose value falls in [Min, Max] (Max 0 = no upper bound).
type FrequencyBucket struct {
	Label  string `json:"label"`
	Min    uint64 `json:"min"`
	Max    uint64 `json:"max"`
	People uint64 `json:"people"`
}

type FrequencyResult struct {
	Measure string            `json:"measure"`
	Days    int               `json:"days"` // days in the range (the most a person can have)
	People  uint64            `json:"people"`
	Average float64           `json:"average"`
	Median  float64           `json:"median"`
	Buckets []FrequencyBucket `json:"buckets"`
}

// eventBuckets are the histogram bars for "events": fine at the low end, where most people are.
var eventBuckets = [][2]uint64{{1, 1}, {2, 2}, {3, 3}, {4, 4}, {5, 5}, {6, 10}, {11, 20}, {21, 50}, {51, 100}, {101, 0}}

func (q *Q) Frequency(ctx context.Context, s FrequencySpec, from, to time.Time) (*FrequencyResult, error) {
	if s.Measure == "" {
		s.Measure = "days"
	}
	per := map[string]string{"days": "uniqExact(" + q.dateSQL("ts") + ")", "events": "count()"}[s.Measure]
	if per == "" {
		return nil, invalid("measure must be days or events")
	}
	var events []string
	if s.Event != "" {
		events = []string{s.Event}
	}
	src, args, err := q.source(ctx, srcOpts{from: from, to: to, events: events, filters: s.Filters})
	if err != nil {
		return nil, err
	}
	days := int(to.Sub(from).Hours()/24 + 0.999)
	res := &FrequencyResult{Measure: s.Measure, Days: days}

	var bounds [][2]uint64
	if s.Measure == "events" {
		bounds = eventBuckets
	} else {
		// One bar per day count, or ranges of days once the range is long (at most ~31 bars).
		width := uint64(1)
		if days > 31 {
			width = uint64((days + 30) / 31)
		}
		for lo := uint64(1); lo <= uint64(days); lo += width {
			hi := lo + width - 1
			if hi > uint64(days) {
				hi = uint64(days)
			}
			bounds = append(bounds, [2]uint64{lo, hi})
		}
	}
	// Bucket index per person, computed in ClickHouse: one row per bar however many people there are.
	los := make([]uint64, len(bounds))
	for i, b := range bounds {
		los[i] = b[0]
	}
	rows, err := q.Conn.Query(ctx, fmt.Sprintf(`
		SELECT arrayLastIndex(lo -> lo <= n, ?) AS b, count() AS people
		FROM (SELECT person, %s AS n FROM %s GROUP BY person)
		GROUP BY b ORDER BY b`, per, src), append([]any{los}, args...)...)
	if err != nil {
		return nil, err
	}
	counts := make([]uint64, len(bounds)+1)
	for rows.Next() {
		var b uint32
		var n uint64
		if err := rows.Scan(&b, &n); err != nil {
			rows.Close()
			return nil, err
		}
		if int(b) < len(counts) {
			counts[b] += n
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, b := range bounds {
		fb := FrequencyBucket{Min: b[0], Max: b[1], People: counts[i+1]}
		switch {
		case b[1] == 0:
			fb.Label = fmt.Sprintf("%d+", b[0])
		case b[0] == b[1]:
			fb.Label = fmt.Sprint(b[0])
		default:
			fb.Label = fmt.Sprintf("%d–%d", b[0], b[1])
		}
		res.Buckets = append(res.Buckets, fb)
	}
	if err := q.Conn.QueryRow(ctx, fmt.Sprintf(`
		SELECT count(), ifNotFinite(avg(n), 0), ifNotFinite(toFloat64(quantileExact(0.5)(n)), 0)
		FROM (SELECT person, %s AS n FROM %s GROUP BY person)`, per, src), args...).Scan(&res.People, &res.Average, &res.Median); err != nil {
		return nil, err
	}
	return res, nil
}
