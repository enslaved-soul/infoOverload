package query

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// CorrelationSpec asks what sets apart the people who got from one funnel step to another from those who
// didn't: the other events they did while in the funnel, and the properties of the step they started from.
type CorrelationSpec struct {
	Funnel FunnelSpec
	From   int // the step people reached (1-based); 0 = 1
	To     int // the step that counts as converting; 0 = the last
}

// CorrelationRow is one event or property value and how converting differs with and without it.
type CorrelationRow struct {
	Event    string `json:"event,omitempty"`    // kind event: the event done in the funnel
	Property string `json:"property,omitempty"` // kind property: a property of the From step's event
	Value    string `json:"value,omitempty"`
	// People who had it, and how many of them converted; the rates are with and without it.
	People      uint64  `json:"people"`
	Converted   uint64  `json:"converted"`
	RateWith    float64 `json:"rate_with"`
	RateWithout float64 `json:"rate_without"`
	Ratio       float64 `json:"ratio"` // RateWith / RateWithout (0 when RateWithout is 0)
	PValue      float64 `json:"p_value"`
	Significant bool    `json:"significant"`
}

type CorrelationResult struct {
	From       int              `json:"from"`
	To         int              `json:"to"`
	Reached    uint64           `json:"reached"`   // people who reached From
	Converted  uint64           `json:"converted"` // of them, people who reached To
	Events     []CorrelationRow `json:"events"`
	Properties []CorrelationRow `json:"properties"`
}

const (
	maxCorrelationRows = 15
	// A value must cover this many people (and at least 1% of them) before it's compared at all.
	minCorrelationPeople = 10
)

// FunnelCorrelation compares converters with people who dropped off between two steps. Events count when
// done between reaching From and converting (or the end of the window, for people who didn't); the steps
// themselves are left out. Properties are those of each person's From-step event, plus platform and app version.
func (q *Q) FunnelCorrelation(ctx context.Context, s CorrelationSpec, from, to time.Time) (*CorrelationResult, error) {
	f := s.Funnel
	f.GroupBy = ""
	if err := f.normalize(); err != nil {
		return nil, err
	}
	n := len(f.Steps)
	if s.From == 0 {
		s.From = 1
	}
	if s.To == 0 {
		s.To = n
	}
	if s.From < 1 || s.To > n || s.From >= s.To {
		return nil, invalid("compare a step with a later one (steps 1 to %d)", n)
	}
	people, pargs, err := q.funnelPeople(ctx, f, from, to)
	if err != nil {
		return nil, err
	}
	// Milliseconds at which each person reached From and To (the greedy step times; -1 when unknown).
	at := func(k int) string {
		if k == 1 {
			return "t_start"
		}
		parts := make([]string, 0, k-1)
		conds := make([]string, 0, k-1)
		for i := 2; i <= k; i++ {
			parts = append(parts, fmt.Sprintf("g%d", i))
			conds = append(conds, fmt.Sprintf("g%d >= 0", i))
		}
		return fmt.Sprintf("if(%s, t_start + %s, -1)", strings.Join(conds, " AND "), strings.Join(parts, " + "))
	}
	wms := int64(f.WindowSeconds) * 1000
	cohort := fmt.Sprintf(`(
		SELECT * FROM (
			SELECT person, level >= %d AS conv, %s AS t_from,
			       if(level >= %d AND %s >= 0, %s, t_start + %d) AS t_end
			FROM %s WHERE level >= %d
		) WHERE t_from >= 0
	)`, s.To, at(s.From), s.To, at(s.To), at(s.To), wms, people, s.From)

	res := &CorrelationResult{From: s.From, To: s.To, Events: []CorrelationRow{}, Properties: []CorrelationRow{}}
	if err := q.Conn.QueryRow(ctx, `SELECT count(), countIf(conv) FROM `+cohort, pargs...).Scan(&res.Reached, &res.Converted); err != nil {
		return nil, err
	}
	if res.Reached == 0 {
		return res, nil
	}

	// Other events done while in the funnel.
	src, sargs, err := q.source(ctx, srcOpts{from: from, to: to.Add(time.Duration(f.WindowSeconds) * time.Second), filters: f.Filters})
	if err != nil {
		return nil, err
	}
	steps := q.expandEvents(f.Steps)
	rows, err := q.Conn.Query(ctx, fmt.Sprintf(`
		SELECT e.event_name, uniqExact(c.person), uniqExactIf(c.person, c.conv)
		FROM %s AS c
		INNER JOIN (SELECT person, event_name, toUnixTimestamp64Milli(ts) AS t FROM %s WHERE event_name NOT IN ? AND event_type != 'identify') AS e
		ON e.person = c.person
		WHERE e.t > c.t_from AND e.t < c.t_end
		GROUP BY e.event_name
		HAVING uniqExact(c.person) >= ?
		ORDER BY uniqExact(c.person) DESC LIMIT 500`, cohort, src),
		append(append(append(append([]any{}, pargs...), sargs...), steps), minSupport(res.Reached))...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r CorrelationRow
		if err := rows.Scan(&r.Event, &r.People, &r.Converted); err != nil {
			rows.Close()
			return nil, err
		}
		res.Events = append(res.Events, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Properties of the From step's event (the one the greedy step times picked).
	stepSrc, stargs, err := q.source(ctx, srcOpts{from: from, to: to.Add(time.Duration(f.WindowSeconds) * time.Second), events: []string{f.Steps[s.From-1]}, filters: f.Filters})
	if err != nil {
		return nil, err
	}
	prows, err := q.Conn.Query(ctx, fmt.Sprintf(`
		SELECT kv.1 AS k, kv.2 AS v, uniqExact(person), uniqExactIf(person, conv)
		FROM (
			SELECT c.person AS person, c.conv AS conv,
			       arrayConcat(
			         arrayFilter(x -> length(x.1) <= 64 AND length(x.2) BETWEEN 1 AND 100,
			           arrayMap(x -> (x.1, multiIf(JSONType(x.2) = 'String', JSONExtractString(x.2), x.2 = 'null', '', x.2)),
			                    JSONExtractKeysAndValuesRaw(e.props))),
			         [('platform', e.platform), ('app_version', e.app_version)]) AS kvs
			FROM %s AS c
			INNER JOIN (SELECT person, toUnixTimestamp64Milli(ts) AS t, props, platform, app_version FROM %s) AS e
			ON e.person = c.person AND e.t = c.t_from
		)
		ARRAY JOIN arrayDistinct(kvs) AS kv
		WHERE kv.2 != ''
		GROUP BY k, v
		HAVING uniqExact(person) >= ?
		ORDER BY uniqExact(person) DESC LIMIT 2000`, cohort, stepSrc),
		append(append(append([]any{}, pargs...), stargs...), minSupport(res.Reached))...)
	if err != nil {
		return nil, err
	}
	for prows.Next() {
		var r CorrelationRow
		if err := prows.Scan(&r.Property, &r.Value, &r.People, &r.Converted); err != nil {
			prows.Close()
			return nil, err
		}
		res.Properties = append(res.Properties, r)
	}
	prows.Close()
	if err := prows.Err(); err != nil {
		return nil, err
	}
	res.Events = scoreCorrelation(res.Events, res.Reached, res.Converted)
	res.Properties = scoreCorrelation(res.Properties, res.Reached, res.Converted)
	return res, nil
}

func minSupport(reached uint64) uint64 {
	return max(minCorrelationPeople, reached/100)
}

// scoreCorrelation fills the rates and test, drops values everyone (or almost no one) had, and keeps the most
// telling ones: significant first, then by how far the ratio is from 1.
func scoreCorrelation(rows []CorrelationRow, reached, converted uint64) []CorrelationRow {
	out := rows[:0]
	for _, r := range rows {
		without := reached - r.People
		if r.People == 0 || without == 0 || r.Converted > converted {
			continue
		}
		r.RateWith = float64(r.Converted) / float64(r.People)
		r.RateWithout = float64(converted-r.Converted) / float64(without)
		if r.RateWithout > 0 {
			r.Ratio = r.RateWith / r.RateWithout
		}
		r.PValue = twoProportionP(r.Converted, r.People, converted-r.Converted, without)
		r.Significant = r.PValue < 0.05
		out = append(out, r)
	}
	strength := func(r CorrelationRow) float64 {
		if r.Ratio <= 0 {
			return math.Inf(1)
		}
		return math.Abs(math.Log(r.Ratio))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Significant != out[j].Significant {
			return out[i].Significant
		}
		return strength(out[i]) > strength(out[j])
	})
	if len(out) > maxCorrelationRows {
		out = out[:maxCorrelationRows]
	}
	return out
}
