package query

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// FlowsSpec asks what people did right after (or right before) an event: the paths of the next few events in the
// same session (or the next 24 hours), starting from each person's first occurrence of the event in the range.
// identify() calls are bookkeeping, not actions, so they are left out of paths.
type FlowsSpec struct {
	Event     string   `json:"event"`     // the anchor
	Direction string   `json:"direction"` // after (default) | before
	Depth     int      `json:"depth"`     // events to follow, 1-5 (default 3)
	Collapse  bool     `json:"collapse"`  // treat repeats in a row (page_view, page_view) as one step
	Within    string   `json:"within"`    // session (default) | day: how far from the anchor paths reach
	Filters   []Filter `json:"filters"`
	Top       int      `json:"top"` // distinct events shown per step, the rest become "Other" (default 6, max 10)
}

type FlowNode struct {
	Step   int    `json:"step"` // 0 = the anchor
	Name   string `json:"name"` // event name, or "Other"
	People uint64 `json:"people"`
	Exits  uint64 `json:"exits"` // people whose path ends here (nothing more in the session)
}

type FlowLink struct {
	Source int    `json:"source"` // index into nodes
	Target int    `json:"target"`
	People uint64 `json:"people"`
}

type FlowsResult struct {
	Event     string     `json:"event"`
	Direction string     `json:"direction"`
	Depth     int        `json:"depth"`
	People    uint64     `json:"people"` // people who did the anchor in the range
	Nodes     []FlowNode `json:"nodes"`
	Links     []FlowLink `json:"links"`
}

// OtherEvents is the node that groups the less common events of a step.
const OtherEvents = "Other"

// sessionlessGap bounds a path when events carry no session id.
const sessionlessGap = time.Hour

// maxFlowPaths: the most common distinct paths fetched per flows report.
const maxFlowPaths = 5000

func (s *FlowsSpec) normalize() error {
	if s.Event == "" {
		return invalid("flows need an event to start from")
	}
	switch s.Direction {
	case "":
		s.Direction = "after"
	case "after", "before":
	default:
		return invalid("direction must be after or before")
	}
	switch s.Within {
	case "":
		s.Within = "session"
	case "session", "day":
	default:
		return invalid("within must be session or day")
	}
	if s.Depth == 0 {
		s.Depth = 3
	}
	if s.Depth < 1 || s.Depth > 5 {
		return invalid("depth must be between 1 and 5")
	}
	if s.Top == 0 {
		s.Top = 6
	}
	if s.Top < 1 || s.Top > 10 {
		return invalid("top must be between 1 and 10")
	}
	return nil
}

// Flows counts the paths, then folds them into nodes per step (the top events plus Other) and the links between them.
func (q *Q) Flows(ctx context.Context, s FlowsSpec, from, to time.Time) (*FlowsResult, error) {
	if err := s.normalize(); err != nil {
		return nil, err
	}
	// Paths can run a little past either end of the range (sessions that straddle it).
	src, args, err := q.source(ctx, srcOpts{from: from.Add(-24 * time.Hour), to: to.Add(24 * time.Hour), filters: s.Filters})
	if err != nil {
		return nil, err
	}
	gap := sessionlessGap.Milliseconds()
	// a = position of the person's first anchor in the range. Same session (or within an hour without sessions).
	near := "(x.3 = ev[a].3 AND (x.3 != '' OR abs(x.1 - ev[a].1) <= ?))"
	if s.Within == "day" {
		near, gap = "abs(x.1 - ev[a].1) <= ?", (24 * time.Hour).Milliseconds()
	}
	var slice string
	if s.Direction == "after" {
		slice = fmt.Sprintf("arrayMap(x -> x.2, arrayFilter(x -> %s, arraySlice(ev, a + 1)))", near)
	} else {
		slice = fmt.Sprintf("arrayReverse(arrayMap(x -> x.2, arrayFilter(x -> %s, arraySlice(ev, 1, a - 1))))", near)
	}
	collapse := "names"
	if s.Collapse {
		collapse = "arrayFilter((n, i) -> i = 1 OR n != names[i - 1], names, arrayEnumerate(names))"
	}
	// Distinct paths can number in the millions (events^depth); the long tail only ever lands in "Other", so
	// the most common maxFlowPaths are fetched and the people on the rest are counted from the window total.
	sql := fmt.Sprintf(`
		SELECT path, count() AS people, sum(count()) OVER () AS total FROM (
			SELECT arraySlice(%s, 1, ?) AS path FROM (
				SELECT %s AS names FROM (
					SELECT arrayFirstIndex(x -> x.2 = ? AND x.1 >= ? AND x.1 < ?, ev) AS a, ev FROM (
						SELECT person, arraySort(x -> x.1, groupArrayIf((toUnixTimestamp64Milli(ts), event_name, session_id),
						       event_type != 'identify' OR event_name = ?)) AS ev
						FROM %s
						GROUP BY person
						HAVING countIf(event_name = ? AND ts >= ? AND ts < ?) > 0
					)
				)
			)
		)
		GROUP BY path
		ORDER BY people DESC, path
		LIMIT %d`, collapse, slice, src, maxFlowPaths)
	all := append([]any{s.Depth, gap, s.Event, from.UnixMilli(), to.UnixMilli(), s.Event}, args...)
	all = append(all, s.Event, from, to)
	rows, err := q.Conn.Query(ctx, sql, all...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var paths []flowPath
	var total uint64
	for rows.Next() {
		var p flowPath
		if err := rows.Scan(&p.steps, &p.people, &total); err != nil {
			return nil, err
		}
		paths = append(paths, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return buildFlows(s, paths, total), nil
}

// flowPath is one distinct sequence of events after (or before) the anchor, and how many people took it.
type flowPath struct {
	steps  []string
	people uint64
}

// buildFlows keeps the `Top` most common events at each step (the rest become Other) and counts the people on each
// link between consecutive steps. People whose path is shorter than the depth exit at their last node.
func buildFlows(s FlowsSpec, paths []flowPath, total uint64) *FlowsResult {
	res := &FlowsResult{Event: s.Event, Direction: s.Direction, Depth: s.Depth, People: total, Nodes: []FlowNode{}, Links: []FlowLink{}}
	if total == 0 {
		return res
	}
	// Top events per step.
	keep := make([]map[string]bool, s.Depth+1)
	for k := 1; k <= s.Depth; k++ {
		counts := map[string]uint64{}
		for _, p := range paths {
			if len(p.steps) >= k {
				counts[p.steps[k-1]] += p.people
			}
		}
		names := make([]string, 0, len(counts))
		for n := range counts {
			names = append(names, n)
		}
		sort.Slice(names, func(i, j int) bool {
			if counts[names[i]] != counts[names[j]] {
				return counts[names[i]] > counts[names[j]]
			}
			return names[i] < names[j]
		})
		keep[k] = map[string]bool{}
		for i, n := range names {
			if i < s.Top {
				keep[k][n] = true
			}
		}
	}
	type key struct {
		step int
		name string
	}
	index := map[key]int{}
	node := func(step int, name string) int {
		k := key{step, name}
		if i, ok := index[k]; ok {
			return i
		}
		index[k] = len(res.Nodes)
		res.Nodes = append(res.Nodes, FlowNode{Step: step, Name: name})
		return index[k]
	}
	type lk struct{ a, b int }
	links := map[lk]uint64{}
	anchor := node(0, s.Event)
	res.Nodes[anchor].People = total
	for _, p := range paths {
		prev := anchor
		for k := 1; k <= s.Depth && k <= len(p.steps); k++ {
			name := p.steps[k-1]
			if !keep[k][name] {
				name = OtherEvents
			}
			cur := node(k, name)
			res.Nodes[cur].People += p.people
			links[lk{prev, cur}] += p.people
			prev = cur
		}
		if len(p.steps) < s.Depth {
			res.Nodes[prev].Exits += p.people
		}
	}
	for l, n := range links {
		res.Links = append(res.Links, FlowLink{Source: l.a, Target: l.b, People: n})
	}
	// Stable output: nodes by step then size (Other last); links by source then size.
	order := make([]int, len(res.Nodes))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := res.Nodes[order[i]], res.Nodes[order[j]]
		if a.Step != b.Step {
			return a.Step < b.Step
		}
		if (a.Name == OtherEvents) != (b.Name == OtherEvents) {
			return b.Name == OtherEvents
		}
		if a.People != b.People {
			return a.People > b.People
		}
		return a.Name < b.Name
	})
	remap := make([]int, len(order))
	nodes := make([]FlowNode, len(order))
	for newIdx, old := range order {
		remap[old] = newIdx
		nodes[newIdx] = res.Nodes[old]
	}
	res.Nodes = nodes
	for i := range res.Links {
		res.Links[i].Source, res.Links[i].Target = remap[res.Links[i].Source], remap[res.Links[i].Target]
	}
	sort.Slice(res.Links, func(i, j int) bool {
		a, b := res.Links[i], res.Links[j]
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.People != b.People {
			return a.People > b.People
		}
		return a.Target < b.Target
	})
	return res
}
