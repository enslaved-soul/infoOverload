package query

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

type FunnelSpec struct {
	Steps         []string `json:"steps"`
	WindowSeconds uint64   `json:"window_seconds"` // a person must finish within this long after step 1
	Filters       []Filter `json:"filters"`
	GroupBy       string   `json:"group_by"` // breakdown by a property of the step-1 event
}

type FunnelStep struct {
	EventName string  `json:"event_name"`
	Users     uint64  `json:"users"`
	Rate      float64 `json:"rate"` // fraction of step-1 people who reached this step
}

type FunnelGroup struct {
	Group string       `json:"group"`
	Steps []FunnelStep `json:"steps"`
}

type FunnelResult struct {
	Steps     []FunnelStep  `json:"steps"`
	Breakdown []FunnelGroup `json:"breakdown,omitempty"`
}

// Funnel counts people (identity-stitched) who did the steps in order within the window, using windowFunnel.
func (q *Q) Funnel(ctx context.Context, s FunnelSpec, from, to time.Time) (*FunnelResult, error) {
	if len(s.Steps) < 2 {
		return nil, invalid("funnel needs at least 2 steps")
	}
	if len(s.Steps) > 8 {
		return nil, invalid("funnel supports at most 8 steps")
	}
	for _, st := range s.Steps {
		if st == "" {
			return nil, invalid("every funnel step needs an event")
		}
	}
	if s.WindowSeconds == 0 {
		s.WindowSeconds = 7 * 24 * 3600
	}
	if s.WindowSeconds > 90*24*3600 {
		return nil, invalid("conversion window is at most 90 days")
	}

	conds := make([]string, len(s.Steps))
	var condArgs []any
	for i, name := range s.Steps {
		conds[i] = "event_name = ?"
		condArgs = append(condArgs, name)
	}
	groupExpr, gargs := "''", []any(nil)
	if s.GroupBy != "" {
		var err error
		if groupExpr, gargs, err = stringExpr(s.GroupBy); err != nil {
			return nil, err
		}
		// The breakdown value is taken from the person's first step-1 event.
		groupExpr = fmt.Sprintf("argMinIf(%s, ts, event_name = ?)", groupExpr)
		gargs = append(gargs, s.Steps[0])
	}
	// Step events are read up to one window past the range, so people who start near the end can still finish.
	src, sargs, err := q.source(ctx, srcOpts{from: from, to: to.Add(time.Duration(s.WindowSeconds) * time.Second), events: unique(s.Steps), filters: s.Filters})
	if err != nil {
		return nil, err
	}
	// Placeholder order: group expr, funnel conditions, source, then the "started in range" bound.
	args := append(append(append(append([]any{}, gargs...), condArgs...), sargs...), s.Steps[0], from, to)
	rows, err := q.Conn.Query(ctx, fmt.Sprintf(`
		SELECT grp, level, count() AS people FROM (
			SELECT person, %s AS grp, windowFunnel(%d)(toDateTime(ts), %s) AS level
			FROM %s
			GROUP BY person
			HAVING countIf(event_name = ? AND ts >= ? AND ts < ?) > 0
		)
		WHERE level > 0
		GROUP BY grp, level`, groupExpr, s.WindowSeconds, strings.Join(conds, ", "), src), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	reached := map[string]map[uint8]uint64{}
	for rows.Next() {
		var g string
		var level uint8
		var n uint64
		if err := rows.Scan(&g, &level, &n); err != nil {
			return nil, err
		}
		g = groupName(g, s.GroupBy)
		if reached[g] == nil {
			reached[g] = map[uint8]uint64{}
		}
		reached[g][level] += n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	overall := map[uint8]uint64{}
	for _, byLevel := range reached {
		for l, n := range byLevel {
			overall[l] += n
		}
	}
	res := &FunnelResult{Steps: funnelSteps(s.Steps, overall)}
	if s.GroupBy != "" {
		for g, byLevel := range reached {
			res.Breakdown = append(res.Breakdown, FunnelGroup{Group: g, Steps: funnelSteps(s.Steps, byLevel)})
		}
		sort.Slice(res.Breakdown, func(i, j int) bool {
			a, b := res.Breakdown[i].Steps[0].Users, res.Breakdown[j].Steps[0].Users
			if a != b {
				return a > b
			}
			return res.Breakdown[i].Group < res.Breakdown[j].Group
		})
		if len(res.Breakdown) > maxSeries {
			res.Breakdown = res.Breakdown[:maxSeries]
		}
	}
	return res, nil
}

// funnelSteps converts "deepest step reached" counts into cumulative per-step counts and rates.
func funnelSteps(steps []string, reached map[uint8]uint64) []FunnelStep {
	cumulative := make([]uint64, len(steps))
	for level, n := range reached {
		for i := 0; i < int(level) && i < len(steps); i++ {
			cumulative[i] += n
		}
	}
	out := make([]FunnelStep, len(steps))
	for i, name := range steps {
		out[i] = FunnelStep{EventName: name, Users: cumulative[i]}
		if i == 0 {
			out[i].Rate = 1
		} else if cumulative[0] > 0 {
			out[i].Rate = float64(cumulative[i]) / float64(cumulative[0])
		}
	}
	if cumulative[0] == 0 {
		out[0].Rate = 0
	}
	return out
}

func unique(xs []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range xs {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}
