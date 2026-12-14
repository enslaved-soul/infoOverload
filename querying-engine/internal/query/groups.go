package query

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

// Groups: accounts, teams, workspaces… Events carry their groups (group type → key) and the SDKs' group() call
// stores each group's properties in group_props. Reports count groups instead of people with Q.Unit; these are
// the lookups behind the group pickers and the group list and profile pages.

// Plural is a group type's plural for labels: company → companies, team → teams, branch → branches.
func Plural(s string) string {
	switch {
	case s == "":
		return s
	case strings.HasSuffix(s, "y") && len(s) > 1 && !strings.ContainsRune("aeiou", rune(s[len(s)-2])):
		return s[:len(s)-1] + "ies"
	case strings.HasSuffix(s, "s"), strings.HasSuffix(s, "x"), strings.HasSuffix(s, "ch"), strings.HasSuffix(s, "sh"):
		return s + "es"
	}
	return s + "s"
}

// GroupType is a group type seen in the project's events, with its properties.
type GroupType struct {
	Type       string           `json:"type"`
	Groups     uint64           `json:"groups"` // distinct keys in the last 30 days
	Properties []PersonProperty `json:"properties"`
}

// GroupTypes lists the group types the project's events used in the last 30 days, most widespread first.
func GroupTypes(ctx context.Context, conn driver.Conn, projectID string) ([]GroupType, error) {
	rows, err := conn.Query(ctx, `
		SELECT t, uniqExact(groups[t]) AS n FROM events ARRAY JOIN mapKeys(groups) AS t
		WHERE project_id = ? AND ts >= now() - INTERVAL 30 DAY
		GROUP BY t ORDER BY n DESC LIMIT 20`, projectID)
	if err != nil {
		return nil, err
	}
	out := []GroupType{}
	for rows.Next() {
		var g GroupType
		if err := rows.Scan(&g.Type, &g.Groups); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, g)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		props, err := groupPropertyKeys(ctx, conn, projectID, out[i].Type)
		if err != nil {
			return nil, err
		}
		out[i].Properties = props
	}
	return out, nil
}

func groupPropertyKeys(ctx context.Context, conn driver.Conn, projectID, typ string) ([]PersonProperty, error) {
	rows, err := conn.Query(ctx, `
		SELECT key, count() AS n, groupUniqArray(5)(substring(val, 1, 60)) FROM (
			SELECT group_key, key, argMax(value, ts) AS val FROM group_props WHERE project_id = ? AND group_type = ? GROUP BY group_key, key
		) WHERE val != '' GROUP BY key ORDER BY n DESC, key LIMIT 100`, projectID, typ)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PersonProperty{}
	for rows.Next() {
		var p PersonProperty
		if err := rows.Scan(&p.Key, &p.People, &p.Samples); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// groupPropertyValues is PropertyValues for group.<type>.<key>: the most common current values among groups.
func groupPropertyValues(ctx context.Context, conn driver.Conn, projectID, typ, key string) ([]string, error) {
	rows, err := conn.Query(ctx, `
		SELECT val, count() AS c FROM (
			SELECT group_key, argMax(value, ts) AS val FROM group_props WHERE project_id = ? AND group_type = ? AND key = ? GROUP BY group_key
		) WHERE val != '' GROUP BY val ORDER BY c DESC LIMIT 50`, projectID, typ, key)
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

// GroupRow is one group in the list: its activity in the range and its properties.
type GroupRow struct {
	Key       string            `json:"key"`
	FirstSeen time.Time         `json:"first_seen"`
	LastSeen  time.Time         `json:"last_seen"`
	Events    uint64            `json:"events"`
	People    uint64            `json:"people"` // distinct people, after identity stitching
	Props     map[string]string `json:"props"`
}

type GroupsResult struct {
	Groups []GroupRow `json:"groups"`
	Total  uint64     `json:"total"`
}

// GroupsSpec selects groups of one type active in a range, most recently active first. Search matches the key
// or any property value; filters are event filters (and group.<type>.<key> filters on its properties).
type GroupsSpec struct {
	Type    string   `json:"type"`
	Search  string   `json:"search"`
	Filters []Filter `json:"filters"`
	Limit   int      `json:"limit"`
	Offset  int      `json:"offset"`
}

func (q *Q) Groups(ctx context.Context, s GroupsSpec, from, to time.Time) (*GroupsResult, error) {
	if !ValidGroupType(s.Type) {
		return nil, invalid("unknown group type %q", s.Type)
	}
	if s.Limit <= 0 || s.Limit > 200 {
		s.Limit = 50
	}
	if s.Offset < 0 || s.Offset > 100000 {
		s.Offset = 0
	}
	// People are counted per group, so read events as people and take the group from each event.
	src, args, err := q.source(ctx, srcOpts{from: from, to: to, filters: s.Filters})
	if err != nil {
		return nil, err
	}
	search, sargs := "", []any{}
	if t := strings.TrimSpace(s.Search); t != "" {
		search = " AND (positionCaseInsensitive(g.key, ?) > 0 OR arrayExists(v -> positionCaseInsensitive(v, ?) > 0, mapValues(p.gprops)))"
		sargs = []any{t, t}
	}
	all := append(append([]any{s.Type}, args...), q.Project, s.Type)
	sql := fmt.Sprintf(`
		SELECT g.key, g.first, g.last, g.events, g.people, p.gprops, count() OVER () AS total FROM (
			SELECT groups[?] AS key, min(ts) AS first, max(ts) AS last, count() AS events, uniqExact(person) AS people
			FROM %s WHERE key != '' GROUP BY key
		) AS g LEFT JOIN %s AS p ON g.key = p.gk
		WHERE 1%s
		ORDER BY g.last DESC, g.key LIMIT %d OFFSET %d`, src, groupPropsSQL, search, s.Limit, s.Offset)
	rows, err := q.Conn.Query(ctx, sql, append(all, sargs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	res := &GroupsResult{Groups: []GroupRow{}}
	for rows.Next() {
		var r GroupRow
		if err := rows.Scan(&r.Key, &r.FirstSeen, &r.LastSeen, &r.Events, &r.People, &r.Props, &res.Total); err != nil {
			return nil, err
		}
		if r.Props == nil {
			r.Props = map[string]string{}
		}
		res.Groups = append(res.Groups, r)
	}
	return res, rows.Err()
}

// GroupProfile is one group: its properties, activity, top events and the people in it.
type GroupProfile struct {
	Type      string            `json:"type"`
	Key       string            `json:"key"`
	Props     map[string]string `json:"props"`
	FirstSeen *time.Time        `json:"first_seen"`
	LastSeen  *time.Time        `json:"last_seen"`
	Events    uint64            `json:"events"`
	TopEvents []EventCount      `json:"top_events"`
	People    []GroupMember     `json:"people"`
}

// GroupMember is a person whose events belong to the group.
type GroupMember struct {
	ID       string    `json:"id"`
	Events   uint64    `json:"events"`
	LastSeen time.Time `json:"last_seen"`
}

func (q *Q) GroupProfile(ctx context.Context, typ, key string) (*GroupProfile, error) {
	if !ValidGroupType(typ) || key == "" || len(key) > 200 {
		return nil, invalid("unknown group")
	}
	p := &GroupProfile{Type: typ, Key: key, Props: map[string]string{}, TopEvents: []EventCount{}, People: []GroupMember{}}
	rows, err := q.Conn.Query(ctx, `
		SELECT key, argMax(value, ts) FROM group_props WHERE project_id = ? AND group_type = ? AND group_key = ? GROUP BY key ORDER BY key`,
		q.Project, typ, key)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			rows.Close()
			return nil, err
		}
		if v != "" {
			p.Props[k] = v
		}
	}
	rows.Close()
	src, args, err := q.source(ctx, srcOpts{filters: []Filter{{Field: "group." + typ, Op: "eq", Value: key}}})
	if err != nil {
		return nil, err
	}
	var first, last time.Time
	if err := q.Conn.QueryRow(ctx, `SELECT count(), min(ts), max(ts) FROM `+src, args...).Scan(&p.Events, &first, &last); err != nil {
		return nil, err
	}
	if p.Events > 0 {
		p.FirstSeen, p.LastSeen = &first, &last
	}
	ev, err := q.Conn.Query(ctx, `SELECT event_name, count() AS c FROM `+src+` GROUP BY event_name ORDER BY c DESC LIMIT 10`, args...)
	if err != nil {
		return nil, err
	}
	for ev.Next() {
		var e EventCount
		if err := ev.Scan(&e.Name, &e.Count); err != nil {
			ev.Close()
			return nil, err
		}
		p.TopEvents = append(p.TopEvents, e)
	}
	ev.Close()
	pp, err := q.Conn.Query(ctx, `SELECT person, count() AS c, max(ts) AS l FROM `+src+` GROUP BY person ORDER BY l DESC LIMIT 100`, args...)
	if err != nil {
		return nil, err
	}
	defer pp.Close()
	for pp.Next() {
		var m GroupMember
		if err := pp.Scan(&m.ID, &m.Events, &m.LastSeen); err != nil {
			return nil, err
		}
		p.People = append(p.People, m)
	}
	return p, pp.Err()
}
