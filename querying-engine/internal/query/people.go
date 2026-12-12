package query

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// PeopleSpec lists people active in a range: optionally only those matching event/person filters (a person is
// listed if any of their events in the range matches), a search on their id or person properties, or a funnel
// selection ("who dropped off after checkout?").
type PeopleSpec struct {
	Search  string           `json:"search"`
	Filters []Filter         `json:"filters"`
	Funnel  *FunnelSelection `json:"funnel"`
	Limit   int              `json:"limit"`
	Offset  int              `json:"offset"`
}

type PersonRow struct {
	ID        string            `json:"id"`
	FirstSeen time.Time         `json:"first_seen"` // within the range
	LastSeen  time.Time         `json:"last_seen"`
	Events    uint64            `json:"events"`
	Platforms []string          `json:"platforms"`
	Props     map[string]string `json:"props"`
}

type PeopleResult struct {
	People []PersonRow `json:"people"`
	Total  uint64      `json:"total"`
}

// People lists matching people, most recently active first.
func (q *Q) People(ctx context.Context, s PeopleSpec, from, to time.Time) (*PeopleResult, error) {
	if s.Limit <= 0 || s.Limit > 200 {
		s.Limit = 50
	}
	if s.Offset < 0 || s.Offset > 100_000 {
		return nil, invalid("offset out of range")
	}
	src, args, err := q.source(ctx, srcOpts{from: from, to: to, filters: s.Filters})
	if err != nil {
		return nil, err
	}
	var where strings.Builder
	if s.Funnel != nil {
		sub, subArgs, err := q.funnelPersonSet(ctx, *s.Funnel, from, to)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&where, " AND person IN (%s)", sub)
		args = append(args, subArgs...)
	}
	if search := strings.TrimSpace(s.Search); search != "" {
		where.WriteString(` AND (positionCaseInsensitive(person, ?) > 0 OR person IN (
			SELECT person FROM person_props WHERE project_id = ? AND positionCaseInsensitive(value, ?) > 0))`)
		args = append(args, search, q.Project, search)
	}
	rows, err := q.Conn.Query(ctx, fmt.Sprintf(`
		SELECT person, min(ts), max(ts) AS last, count(), groupUniqArray(4)(platform), count() OVER () AS total
		FROM %s
		WHERE 1%s
		GROUP BY person
		ORDER BY last DESC, person
		LIMIT ? OFFSET ?`, src, where.String()), append(args, s.Limit, s.Offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	res := &PeopleResult{People: []PersonRow{}}
	for rows.Next() {
		var p PersonRow
		if err := rows.Scan(&p.ID, &p.FirstSeen, &p.LastSeen, &p.Events, &p.Platforms, &res.Total); err != nil {
			return nil, err
		}
		p.Props = map[string]string{}
		res.People = append(res.People, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(res.People) == 0 {
		return res, nil
	}
	ids := make([]any, len(res.People))
	byID := map[string]*PersonRow{}
	for i := range res.People {
		ids[i] = res.People[i].ID
		byID[res.People[i].ID] = &res.People[i]
	}
	props, err := q.Conn.Query(ctx, fmt.Sprintf(`
		SELECT person, key, argMax(value, ts) AS v FROM person_props
		WHERE project_id = ? AND person IN (%s)
		GROUP BY person, key HAVING v != ''`, strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", ")), append([]any{q.Project}, ids...)...)
	if err != nil {
		return nil, err
	}
	defer props.Close()
	for props.Next() {
		var id, k, v string
		if err := props.Scan(&id, &k, &v); err != nil {
			return nil, err
		}
		if p := byID[id]; p != nil {
			p.Props[k] = v
		}
	}
	return res, props.Err()
}

// Person is one person's profile: their properties, the ids that were stitched into them, and activity totals.
type Person struct {
	ID          string            `json:"id"`
	Props       map[string]string `json:"props"`
	PropsSetAt  time.Time         `json:"props_set_at,omitzero"`
	FirstSeen   time.Time         `json:"first_seen"`
	LastSeen    time.Time         `json:"last_seen"`
	Events      uint64            `json:"events"`
	Sessions    uint64            `json:"sessions"`
	Platforms   []string          `json:"platforms"`
	AppVersions []string          `json:"app_versions"`
	DeviceIDs   []string          `json:"device_ids"` // anonymous ids that belong to this person
	TopEvents   []EventCount      `json:"top_events"`
}

type EventCount struct {
	Name  string `json:"name"`
	Count uint64 `json:"count"`
}

// PersonEvent is one event in a person's activity feed.
type PersonEvent struct {
	TS         time.Time `json:"ts"`
	Name       string    `json:"name"`
	Type       string    `json:"type"`
	SessionID  string    `json:"session_id"`
	Platform   string    `json:"platform"`
	AppVersion string    `json:"app_version"`
	Props      string    `json:"props"` // JSON
}

// personSource is source() narrowed to one person: events with their user id, from their anonymous ids, or
// (for someone never identified) with that anonymous id. The outer person check keeps stitching exact.
func (q *Q) personSource(ctx context.Context, id string) (string, []any, error) {
	return q.source(ctx, srcOpts{person: id})
}

// Person returns a profile, or nil when nobody with that id has any events.
func (q *Q) Person(ctx context.Context, id string) (*Person, error) {
	if id == "" || len(id) > 256 {
		return nil, invalid("invalid person id")
	}
	src, args, err := q.personSource(ctx, id)
	if err != nil {
		return nil, err
	}
	p := &Person{ID: id, Props: map[string]string{}, TopEvents: []EventCount{}}
	err = q.Conn.QueryRow(ctx, fmt.Sprintf(`
		SELECT count(), min(ts), max(ts), uniqExactIf(session_id, session_id != ''),
		       groupUniqArray(10)(platform), arraySort(groupUniqArray(10)(app_version)), arraySort(groupUniqArrayIf(20)(anon_id, anon_id != ''))
		FROM %s`, src), args...).Scan(&p.Events, &p.FirstSeen, &p.LastSeen, &p.Sessions, &p.Platforms, &p.AppVersions, &p.DeviceIDs)
	if err != nil {
		return nil, err
	}
	if p.Events == 0 {
		return nil, nil
	}
	// Exact counts for the most frequent events.
	rows, err := q.Conn.Query(ctx, fmt.Sprintf(`SELECT event_name, count() AS c FROM %s GROUP BY event_name ORDER BY c DESC LIMIT 8`, src), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e EventCount
		if err := rows.Scan(&e.Name, &e.Count); err != nil {
			return nil, err
		}
		p.TopEvents = append(p.TopEvents, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	props, err := q.Conn.Query(ctx, `
		SELECT key, argMax(value, ts) AS v, max(ts) FROM person_props
		WHERE project_id = ? AND person = ? GROUP BY key HAVING v != '' ORDER BY key`, q.Project, id)
	if err != nil {
		return nil, err
	}
	defer props.Close()
	for props.Next() {
		var k, v string
		var at time.Time
		if err := props.Scan(&k, &v, &at); err != nil {
			return nil, err
		}
		p.Props[k] = v
		if at.After(p.PropsSetAt) {
			p.PropsSetAt = at
		}
	}
	return p, props.Err()
}

// PersonEvents returns a person's events before `before` (zero = now), newest first.
func (q *Q) PersonEvents(ctx context.Context, id string, before time.Time, limit int) ([]PersonEvent, error) {
	if id == "" || len(id) > 256 {
		return nil, invalid("invalid person id")
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	src, args, err := q.personSource(ctx, id)
	if err != nil {
		return nil, err
	}
	cond := ""
	if !before.IsZero() {
		cond = " WHERE ts < ?"
		args = append(args, before)
	}
	rows, err := q.Conn.Query(ctx, fmt.Sprintf(`
		SELECT ts, event_name, event_type, session_id, platform, app_version, props FROM %s%s
		ORDER BY ts DESC LIMIT ?`, src, cond), append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PersonEvent{}
	for rows.Next() {
		var e PersonEvent
		if err := rows.Scan(&e.TS, &e.Name, &e.Type, &e.SessionID, &e.Platform, &e.AppVersion, &e.Props); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
