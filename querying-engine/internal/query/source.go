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
	// Unit counts groups of this type instead of people ("company": unique companies, funnels and retention of
	// companies). Every report counts the source's person column, so this is the only switch. "" = people.
	Unit string
	// FirstSeen says the first_seen table is complete (see firstTimes). False: first times are computed from
	// events, which reads a project's whole history.
	FirstSeen bool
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

// groupPropsType is the group type whose properties a filter or field reads (group.<type>.<key>), "" for none.
// One report reads the properties of one group type at most.
func (o srcOpts) groupPropsType() (string, error) {
	typ := ""
	check := func(field string) error {
		t, key, ok := groupField(field)
		if !ok || key == "" {
			return nil
		}
		if typ != "" && t != typ {
			return invalid("a report can use the properties of one group type (got %s and %s)", typ, t)
		}
		typ = t
		return nil
	}
	for _, f := range o.filters {
		if err := check(f.Field); err != nil {
			return "", err
		}
	}
	for _, f := range o.fields {
		if err := check(f); err != nil {
			return "", err
		}
	}
	return typ, nil
}

// groupPropsSQL is one row per group of a type with its latest value of every property: gprops['plan'] = 'pro'.
const groupPropsSQL = `(
	SELECT group_key AS gk, mapFromArrays(groupArray(key), groupArray(val)) AS gprops FROM (
		SELECT group_key, key, argMax(value, ts) AS val FROM group_props WHERE project_id = ? AND group_type = ? GROUP BY group_key, key
	) GROUP BY group_key
)`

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
	who, identities := personExpr, `
				LEFT JOIN (
					SELECT anon_id AS aid, argMax(user_id, ts) AS uid FROM identities WHERE project_id = ? GROUP BY anon_id
				) AS m ON e.anon_id = m.aid`
	if q.Unit != "" {
		// Counting groups: an event belongs to its group of that type, and events without one don't count.
		if !ValidGroupType(q.Unit) {
			return "", nil, invalid("unknown group type %q", q.Unit)
		}
		if o.needsPersonProps() || o.person != "" {
			return "", nil, invalid("person properties and people don't apply when counting %s groups", q.Unit)
		}
		who, identities = "e.groups[?]", ""
		args = append(args, q.Unit, q.Project)
		inner = append(inner, "e.groups[?] != ''")
		args = append(args, q.Unit)
	} else {
		args = append(args, q.Project, q.Project)
	}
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
	// Person and group properties are joined only when something reads them (a user.<key> or
	// group.<type>.<key> filter or breakdown).
	join := ""
	var joinArgs []any
	if o.needsPersonProps() {
		join = " LEFT JOIN " + personPropsSQL + " AS u ON s.person = u.pid"
		joinArgs = []any{q.Project}
	}
	gtype, err := o.groupPropsType()
	if err != nil {
		return "", nil, err
	}
	if gtype != "" {
		join += " LEFT JOIN " + groupPropsSQL + " AS g ON s.groups[?] = g.gk"
		joinArgs = append(joinArgs, q.Project, gtype, gtype)
	}
	if join != "" {
		join = " AS s" + join
	}
	sql := fmt.Sprintf(`(
		SELECT * FROM (
			SELECT %s AS event_name, e.event_type AS event_type, e.ts AS ts,
			       e.user_id AS user_id, e.anon_id AS anon_id, e.session_id AS session_id,
			       e.platform AS platform, e.app_version AS app_version, e.os_version AS os_version,
			       e.device_model AS device_model, e.props AS props, e.groups AS groups,
			       %s AS person
			FROM events AS e%s
			WHERE %s
		)%s WHERE 1%s
	)`, nameExpr, who, identities, strings.Join(inner, " AND "), join, where)
	return sql, append(append(args, joinArgs...), whereArgs...), nil
}

// firstTimes returns a subquery of (person, first_ts): when each person first did one of o.events (any event when
// empty), over all of the project's history. o.from is ignored; o.to and o.filters narrow the events as in source.
//
// Without filters, and counting people, it reads first_seen (filled by a materialized view on events): one row per
// id and event instead of every event ever stored. Anonymous ids are mapped to their user exactly as source does,
// so the result is the same. An upper bound (o.to) can be dropped there: a first time at or after it is excluded
// by every caller anyway, and the earliest event before it is then the true first time. Otherwise it groups the
// events themselves.
func (q *Q) firstTimes(ctx context.Context, o srcOpts) (string, []any, error) {
	o.from = time.Time{}
	if !q.FirstSeen || q.Unit != "" || len(o.filters) > 0 || len(o.fields) > 0 || o.person != "" {
		src, args, err := q.source(ctx, o)
		if err != nil {
			return "", nil, err
		}
		return "(SELECT person, min(ts) AS first_ts FROM " + src + " GROUP BY person)", args, nil
	}
	args := []any{q.Project, q.Project}
	names := "f.event_name = ''"
	if events := q.expandEvents(o.events); len(events) > 0 {
		names = "f.event_name IN (" + strings.TrimSuffix(strings.Repeat("?, ", len(events)), ", ") + ")"
		for _, e := range events {
			args = append(args, e)
		}
	}
	return `(
		SELECT if(f.anon = 0, f.id, if(m.uid != '', m.uid, f.id)) AS person, min(f.ts) AS first_ts
		FROM first_seen AS f
		LEFT JOIN (
			SELECT anon_id AS aid, argMax(user_id, ts) AS uid FROM identities WHERE project_id = ? GROUP BY anon_id
		) AS m ON f.id = m.aid
		WHERE f.project_id = ? AND ` + names + `
		GROUP BY person
	)`, args, nil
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
		if q.Unit != "" {
			return "", nil, invalid("cohorts are groups of people; they don't apply when counting %s groups", q.Unit)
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
