package query

import (
	"context"
	"fmt"
	"strings"
)

// CohortDef is a behavioural cohort: the people who match all (or any) of the conditions, evaluated now.
//
//	{"match": "all", "conditions": [
//	  {"type": "did",        "event": "purchase", "op": "gte", "count": 2, "days": 30},
//	  {"type": "did_not",    "event": "app_opened", "days": 7},
//	  {"type": "first_seen", "days": 14},
//	  {"type": "property",   "days": 90, "filters": [{"field": "user.plan", "op": "eq", "value": "pro"}]},
//	  {"type": "funnel",     "days": 30, "steps": ["signup", "purchase"], "window_days": 14, "step": 1, "mode": "dropped"}
//	]}
type CohortDef struct {
	Match      string            `json:"match"` // all | any
	Conditions []CohortCondition `json:"conditions"`
}

type CohortCondition struct {
	Type    string   `json:"type"`    // did | did_not | first_seen | property | funnel
	Event   string   `json:"event"`   // did / did_not: event name, "" = any event
	Filters []Filter `json:"filters"` // did / did_not / funnel: filters on the events; property: user.<key> filters
	Op      string   `json:"op"`      // did: gte | lte | eq (default gte)
	Count   int      `json:"count"`   // did: how many times (default 1)
	Days    int      `json:"days"`    // within the last N days (funnel: started in the last N days)

	// funnel: people who reached step `step` (mode "reached") or stopped there (mode "dropped")
	Steps      []string `json:"steps,omitempty"`
	WindowDays int      `json:"window_days,omitempty"`
	Step       int      `json:"step,omitempty"`
	Mode       string   `json:"mode,omitempty"`
	Exclude    []string `json:"exclude,omitempty"`
}

func (c CohortCondition) funnel() FunnelSelection {
	return FunnelSelection{
		FunnelSpec: FunnelSpec{Steps: c.Steps, WindowSeconds: uint64(max(c.WindowDays, 0)) * 86400, Filters: c.Filters, Exclude: c.Exclude},
		Step:       c.Step, Mode: c.Mode,
	}
}

const (
	maxCohortConditions = 6
	maxCohortDays       = 365
)

// Validate normalises defaults and rejects definitions that cannot be evaluated.
func (d *CohortDef) Validate() error {
	if d.Match == "" {
		d.Match = "all"
	}
	if d.Match != "all" && d.Match != "any" {
		return invalid("match must be all or any")
	}
	if len(d.Conditions) == 0 {
		return invalid("a cohort needs at least one condition")
	}
	if len(d.Conditions) > maxCohortConditions {
		return invalid("at most %d conditions", maxCohortConditions)
	}
	for i := range d.Conditions {
		c := &d.Conditions[i]
		if c.Filters == nil {
			c.Filters = []Filter{} // stored as [] rather than null
		}
		if c.Days <= 0 || c.Days > maxCohortDays {
			return invalid("condition %d: days must be between 1 and %d", i+1, maxCohortDays)
		}
		switch c.Type {
		case "did":
			if c.Op == "" {
				c.Op = "gte"
			}
			if c.Op != "gte" && c.Op != "lte" && c.Op != "eq" {
				return invalid("condition %d: op must be gte, lte or eq", i+1)
			}
			if c.Count == 0 && c.Op == "gte" {
				c.Count = 1
			}
			if c.Count < 0 || c.Count > 1_000_000 {
				return invalid("condition %d: count out of range", i+1)
			}
		case "did_not":
		case "first_seen":
		case "property":
			if len(c.Filters) == 0 {
				return invalid("condition %d: pick a person property", i+1)
			}
			for _, f := range c.Filters {
				if !userField(f.Field) {
					return invalid("condition %d: property conditions filter on person properties (user.<key>)", i+1)
				}
			}
		case "funnel":
			if c.WindowDays <= 0 {
				c.WindowDays = 7
			}
			f := c.funnel()
			if err := f.normalize(); err != nil {
				return invalid("condition %d: %v", i+1, strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "))
			}
			c.Mode = f.Mode
		default:
			return invalid("condition %d: type must be did, did_not, first_seen, property or funnel", i+1)
		}
		for _, f := range c.Filters {
			if f.Field == "cohort" {
				return invalid("condition %d: cohorts cannot be nested", i+1)
			}
		}
	}
	return nil
}

// cohortSQL compiles a cohort to `SELECT person FROM ... GROUP BY person HAVING ...` with its args.
// The people considered are everyone active in the longest window any condition looks at, so "did not"
// means "was around in that window but did not".
func (q *Q) cohortSQL(ctx context.Context, d CohortDef) (string, []any, error) {
	if err := d.Validate(); err != nil {
		return "", nil, err
	}
	now := q.now()
	maxDays := 0
	for _, c := range d.Conditions {
		maxDays = max(maxDays, c.Days)
	}
	var fields []string // condition filters are applied here, so person properties they read must be joined
	for _, c := range d.Conditions {
		for _, f := range c.Filters {
			fields = append(fields, f.Field)
		}
	}
	src, args, err := q.source(ctx, srcOpts{from: now.AddDate(0, 0, -maxDays), to: now, fields: fields})
	if err != nil {
		return "", nil, err
	}

	conds := make([]string, 0, len(d.Conditions))
	for _, c := range d.Conditions {
		since := now.AddDate(0, 0, -c.Days)
		switch c.Type {
		case "did", "did_not":
			match := "ts >= ?"
			cargs := []any{since}
			if c.Event != "" {
				match += " AND event_name = ?"
				cargs = append(cargs, c.Event)
			}
			where, wargs, err := whereClause(c.Filters)
			if err != nil {
				return "", nil, err
			}
			match += where
			cargs = append(cargs, wargs...)
			if c.Type == "did_not" {
				conds = append(conds, fmt.Sprintf("countIf(%s) = 0", match))
			} else {
				op := map[string]string{"gte": ">=", "lte": "<=", "eq": "="}[c.Op]
				conds = append(conds, fmt.Sprintf("countIf(%s) %s ?", match, op))
				cargs = append(cargs, uint64(c.Count))
			}
			args = append(args, cargs...)
		case "property":
			where, wargs, err := whereClause(c.Filters)
			if err != nil {
				return "", nil, err
			}
			conds = append(conds, fmt.Sprintf("countIf(ts >= ?%s) > 0", where))
			args = append(append(args, since), wargs...)
		case "funnel":
			sub, subArgs, err := q.funnelPersonSet(ctx, c.funnel(), since, now)
			if err != nil {
				return "", nil, err
			}
			conds = append(conds, fmt.Sprintf("person IN (%s)", sub))
			args = append(args, subArgs...)
		case "first_seen":
			// First event ever (all time), not just inside the window.
			all, allArgs, err := q.source(ctx, srcOpts{})
			if err != nil {
				return "", nil, err
			}
			conds = append(conds, fmt.Sprintf("person IN (SELECT person FROM %s GROUP BY person HAVING min(ts) >= ?)", all))
			args = append(append(args, allArgs...), since)
		}
	}
	joiner := " AND "
	if d.Match == "any" {
		joiner = " OR "
	}
	return fmt.Sprintf("SELECT person FROM %s GROUP BY person HAVING %s", src, strings.Join(conds, joiner)), args, nil
}

type CohortPreview struct {
	Size   uint64   `json:"size"`
	Sample []string `json:"sample"` // a few member ids, to sanity-check the definition
}

// PreviewCohort counts the people currently in a cohort.
func (q *Q) PreviewCohort(ctx context.Context, d CohortDef) (*CohortPreview, error) {
	sub, args, err := q.cohortSQL(ctx, d)
	if err != nil {
		return nil, err
	}
	out := &CohortPreview{Sample: []string{}}
	if err := q.Conn.QueryRow(ctx, "SELECT count() FROM ("+sub+")", args...).Scan(&out.Size); err != nil {
		return nil, err
	}
	rows, err := q.Conn.Query(ctx, "SELECT person FROM ("+sub+") ORDER BY person LIMIT 10", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out.Sample = append(out.Sample, p)
	}
	return out, rows.Err()
}
