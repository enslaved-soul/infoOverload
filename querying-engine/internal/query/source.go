package query

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// Q carries what every query needs: the connection, the project being queried, a way to load the project's saved
// cohorts (for "cohort" filters) and the clock.
type Q struct {
	Conn    driver.Conn
	Project string
	// Cohort returns a saved cohort of this project by id. Nil disables cohort filters.
	Cohort func(ctx context.Context, id string) (*CohortDef, error)
	Now    time.Time
	// Merges maps a misspelled or old event name to the one it was merged into ("Sign Up" -> "signup").
	// Every report then sees only the merged name, and picking it also reads the old one.
	Merges map[string]string
	// Loc is the project's time zone: days, weeks and hours start at its midnight and on its hours. Nil = UTC.
	Loc *time.Location
}

func (q *Q) loc() *time.Location {
	if q.Loc == nil {
		return time.UTC
	}
	return q.Loc
}

// tzSQL is the project's time zone as a ClickHouse string literal. Zone names come from time.LoadLocation
// (letters, digits, / _ + -), so quoting is enough.
func (q *Q) tzSQL() string { return "'" + strings.ReplaceAll(q.loc().String(), "'", "") + "'" }

// expandEvents adds every name merged into one of events, so the primary-key filter still finds them.
func (q *Q) expandEvents(events []string) []string {
	if len(q.Merges) == 0 || len(events) == 0 {
		return events
	}
	want := map[string]bool{}
	for _, e := range events {
		want[e] = true
	}
	out := append([]string{}, events...)
	for from, to := range q.Merges {
		if want[to] && !want[from] {
			out = append(out, from)
			want[from] = true
		}
	}
	return out
}

// eventNameSQL is the event name every report sees: the merged name where one is set.
func (q *Q) eventNameSQL() (string, []any) {
	if len(q.Merges) == 0 {
		return "e.event_name", nil
	}
	from := make([]string, 0, len(q.Merges))
	to := make([]string, 0, len(q.Merges))
	for f, t := range q.Merges {
		from, to = append(from, f), append(to, t)
	}
	return "transform(e.event_name, ?, ?, e.event_name)", []any{from, to}
}

func (q *Q) now() time.Time {
	if q.Now.IsZero() {
		return time.Now().UTC()
	}
	return q.Now.UTC()
}

// srcOpts selects the events a query reads.
type srcOpts struct {
	from, to time.Time // zero = unbounded
	events   []string  // empty = any event
	filters  []Filter  // column, property and cohort filters
	fields   []string  // other fields the caller reads from the rows (breakdowns), so person properties get joined
	person   string    // only this person's events
}

// needsPersonProps reports whether any filter or field reads a person property (user.<key>).
func (o srcOpts) needsPersonProps() bool {
	for _, f := range o.filters {
		if userField(f.Field) {
			return true
		}
	}
	for _, f := range o.fields {
		if userField(f) {
			return true
		}
	}
	return false
}

// personPropsSQL is one row per person with their latest value of every property: uprops['plan'] = 'pro'.
const personPropsSQL = `(
	SELECT person AS pid, mapFromArrays(groupArray(key), groupArray(val)) AS uprops FROM (
		SELECT person, key, argMax(value, ts) AS val FROM person_props WHERE project_id = ? GROUP BY person, key
	) GROUP BY person
)`

// personExpr is who an event belongs to. Identity stitching: an event with a user id belongs to that user; an
// anonymous event belongs to the user its anonymous id was later identified as (the identities table, kept up
// to date by a materialized view on events); otherwise it stays with the anonymous id.
const personExpr = "if(e.user_id != '', e.user_id, if(m.uid != '', m.uid, e.anon_id))"

// source returns a subquery of the project's events with a resolved `person` column, and its bind args.
// The time and event-name conditions stay next to the table so ClickHouse can use the primary key
// (project_id, event_name, ts); filters (including cohort membership) apply on the outside.
func (q *Q) source(ctx context.Context, o srcOpts) (string, []any, error) {
	inner := []string{"e.project_id = ?"}
	nameExpr, args := q.eventNameSQL() // placeholders in the SELECT list come first
	args = append(args, q.Project, q.Project)
	o.events = q.expandEvents(o.events)
	if !o.from.IsZero() {
		inner = append(inner, "e.ts >= ?")
		args = append(args, o.from)
	}
	if !o.to.IsZero() {
		inner = append(inner, "e.ts < ?")
		args = append(args, o.to)
	}
	if len(o.events) > 0 {
		inner = append(inner, "e.event_name IN ("+strings.TrimSuffix(strings.Repeat("?, ", len(o.events)), ", ")+")")
		for _, ev := range o.events {
			args = append(args, ev)
		}
	}
	if o.person != "" {
		// Narrow the scan to the ids that can belong to the person; the outer check below keeps stitching exact.
		inner = append(inner, "(e.user_id = ? OR e.anon_id = ? OR e.anon_id IN (SELECT anon_id FROM identities WHERE project_id = ? AND user_id = ?))")
		args = append(args, o.person, o.person, q.Project, o.person)
	}
	where, whereArgs, err := q.filterSQL(ctx, o.filters)
	if err != nil {
		return "", nil, err
	}
	if o.person != "" {
		where += " AND person = ?"
		whereArgs = append(whereArgs, o.person)
	}
	// Person properties are joined only when something reads them (a user.<key> filter or breakdown).
	join := ""
	var joinArgs []any
	if o.needsPersonProps() {
		join = " AS s LEFT JOIN " + personPropsSQL + " AS u ON s.person = u.pid"
		joinArgs = []any{q.Project}
	}
	sql := fmt.Sprintf(`(
		SELECT * FROM (
			SELECT %s AS event_name, e.event_type AS event_type, e.ts AS ts,
			       e.user_id AS user_id, e.anon_id AS anon_id, e.session_id AS session_id,
			       e.platform AS platform, e.app_version AS app_version, e.os_version AS os_version,
			       e.device_model AS device_model, e.props AS props,
			       %s AS person
			FROM events AS e
			LEFT JOIN (
				SELECT anon_id AS aid, argMax(user_id, ts) AS uid FROM identities WHERE project_id = ? GROUP BY anon_id
			) AS m ON e.anon_id = m.aid
			WHERE %s
		)%s WHERE 1%s
	)`, nameExpr, personExpr, strings.Join(inner, " AND "), join, where)
	return sql, append(append(args, joinArgs...), whereArgs...), nil
}

// filterSQL is whereClause plus cohort membership filters ({field: "cohort", op: "in"|"not_in", value: id}).
func (q *Q) filterSQL(ctx context.Context, filters []Filter) (string, []any, error) {
	if len(filters) > maxFilters {
		return "", nil, invalid("at most %d filters", maxFilters)
	}
	cohorts := 0
	for _, f := range filters {
		if f.Field == "cohort" {
			cohorts++
		}
	}
	if cohorts > maxCohortFilters {
		return "", nil, invalid("at most %d cohort filters", maxCohortFilters)
	}
	var plain []Filter
	var sb strings.Builder
	var args []any
	for _, f := range filters {
		if f.Field != "cohort" {
			plain = append(plain, f)
			continue
		}
		if f.Op != "in" && f.Op != "not_in" {
			return "", nil, invalid("cohort filters use in or not_in")
		}
		if q.Cohort == nil {
			return "", nil, invalid("cohort filters are not available here")
		}
		def, err := q.Cohort(ctx, f.Value)
		if err != nil {
			return "", nil, err
		}
		sub, subArgs, err := q.cohortSQL(ctx, *def)
		if err != nil {
			return "", nil, err
		}
		not := ""
		if f.Op == "not_in" {
			not = "NOT "
		}
		fmt.Fprintf(&sb, " AND person %sIN (%s)", not, sub)
		args = append(args, subArgs...)
	}
	where, whereArgs, err := whereClause(plain)
	if err != nil {
		return "", nil, err
	}
	// Column/property filters first, then cohorts: the SQL text and args must stay in the same order.
	return where + sb.String(), append(whereArgs, args...), nil
}
