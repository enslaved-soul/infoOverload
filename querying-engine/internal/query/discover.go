package query

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
)

type EventInfo struct {
	Name        string   `json:"name"`
	Count       uint64   `json:"count"`
	Description string   `json:"description,omitempty"`
	Hidden      bool     `json:"hidden,omitempty"`
	Merged      []string `json:"merged,omitempty"` // names merged into this one
}

// FoldMerged moves the counts of merged names onto the name they were merged into, and keeps the list sorted
// by count. A merged-into name nobody sends any more still appears while its old names do.
func FoldMerged(events []EventInfo, merges map[string]string) []EventInfo {
	if len(merges) == 0 {
		return events
	}
	idx := map[string]int{}
	out := []EventInfo{}
	add := func(name string, n uint64, from string) {
		i, ok := idx[name]
		if !ok {
			i = len(out)
			idx[name] = i
			out = append(out, EventInfo{Name: name})
		}
		out[i].Count += n
		if from != "" {
			out[i].Merged = append(out[i].Merged, from)
		}
	}
	for _, e := range events {
		if to, ok := merges[e.Name]; ok {
			add(to, e.Count, e.Name)
		} else {
			add(e.Name, e.Count, "")
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Count > out[j].Count })
	return out
}

// EventNames lists the most common event names seen in the last 30 days, for the builder's pickers.
func EventNames(ctx context.Context, conn driver.Conn, projectID string) ([]EventInfo, error) {
	rows, err := conn.Query(ctx, `
		SELECT event_name, count() AS c FROM events
		WHERE project_id = ? AND ts >= now() - INTERVAL 30 DAY
		GROUP BY event_name ORDER BY c DESC LIMIT 500`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EventInfo{}
	for rows.Next() {
		var e EventInfo
		if err := rows.Scan(&e.Name, &e.Count); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// PropertyKeys samples recent events and returns the distinct property keys.
func PropertyKeys(ctx context.Context, conn driver.Conn, projectID, event string) ([]string, error) {
	q := `SELECT DISTINCT arrayJoin(JSONExtractKeys(props)) AS k FROM (
		SELECT props FROM events WHERE project_id = ? AND ts >= now() - INTERVAL 30 DAY`
	args := []any{projectID}
	if event != "" {
		q += ` AND event_name = ?`
		args = append(args, event)
	}
	q += ` LIMIT 20000) ORDER BY k LIMIT 200`
	rows, err := conn.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// PersonProperty is a key people have been given with identify(): how many people have it, and common values.
type PersonProperty struct {
	Key     string   `json:"key"`
	People  uint64   `json:"people"`
	Samples []string `json:"samples"`
}

// PersonProperties lists the person-property keys of a project, most widespread first.
func PersonProperties(ctx context.Context, conn driver.Conn, projectID string) ([]PersonProperty, error) {
	rows, err := conn.Query(ctx, `
		SELECT key, count() AS people, groupUniqArray(5)(substring(val, 1, 60)) FROM (
			SELECT person, key, argMax(value, ts) AS val FROM person_props WHERE project_id = ? GROUP BY person, key
		) WHERE val != '' GROUP BY key ORDER BY people DESC, key LIMIT 200`, projectID)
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

// personPropertyValues is PropertyValues for user.<key>: the most common current values among people.
func personPropertyValues(ctx context.Context, conn driver.Conn, projectID, key string) ([]string, error) {
	rows, err := conn.Query(ctx, `
		SELECT val, count() AS c FROM (
			SELECT person, argMax(value, ts) AS val FROM person_props WHERE project_id = ? AND key = ? GROUP BY person
		) WHERE val != '' GROUP BY val ORDER BY c DESC LIMIT 50`, projectID, key)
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

// PropertyValues returns the most common values of a field, for filter value suggestions.
func PropertyValues(ctx context.Context, conn driver.Conn, projectID, event, field string) ([]string, error) {
	if key, ok := strings.CutPrefix(field, "user."); ok {
		if !propKeyRe.MatchString(key) {
			return nil, invalid("unknown field %q", field)
		}
		return personPropertyValues(ctx, conn, projectID, key)
	}
	if typ, key, ok := groupField(field); ok && key != "" {
		if !ValidGroupType(typ) || !propKeyRe.MatchString(key) {
			return nil, invalid("unknown field %q", field)
		}
		return groupPropertyValues(ctx, conn, projectID, typ, key)
	}
	expr, exprArgs, err := stringExpr(field)
	if err != nil {
		return nil, err
	}
	args := append([]any{}, exprArgs...)
	args = append(args, projectID)
	q := `SELECT ` + expr + ` AS v, count() AS c FROM events
		WHERE project_id = ? AND ts >= now() - INTERVAL 30 DAY`
	if event != "" {
		q += ` AND event_name = ?`
		args = append(args, event)
	}
	q += ` GROUP BY v HAVING v != '' ORDER BY c DESC LIMIT 50`
	rows, err := conn.Query(ctx, q, args...)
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

// ---- schema explorer ----

// sampleEvents bounds how many recent events per event name are inspected for property discovery,
// so the cost doesn't grow with volume.
const sampleEvents = 1000

type PropertyInfo struct {
	Key      string   `json:"key"`
	Types    []string `json:"types"`    // string | number | boolean | array | object | null (usually one)
	Count    uint64   `json:"count"`    // sampled events carrying the key
	Coverage float64  `json:"coverage"` // Count / sampled events for this event name
	Samples  []string `json:"samples"`
}

type EventSchema struct {
	Name       string         `json:"name"`
	Count      uint64         `json:"count"`
	Users      uint64         `json:"users"`
	FirstSeen  time.Time      `json:"first_seen"`
	LastSeen   time.Time      `json:"last_seen"`
	EventTypes []string       `json:"event_types"`
	Platforms  []string       `json:"platforms"`
	Sampled    uint64         `json:"sampled"`
	Properties []PropertyInfo `json:"properties"`
}

func sortedNonEmpty(in []string) []string {
	out := make([]string, 0, len(in))
	for _, v := range in {
		if v != "" {
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

// jsonKind maps ClickHouse's JSONType names onto the few kinds users care about.
func jsonKind(t string) string {
	switch t {
	case "Int64", "UInt64", "Double":
		return "number"
	case "Bool":
		return "boolean"
	case "String", "Array", "Object", "Null":
		return strings.ToLower(t)
	default:
		return strings.ToLower(t)
	}
}

// Schema describes every event name seen since `from`: volume, users, activity window and the
// properties (with types, coverage and sample values) found in the most recent events of each.
// Users are identity-stitched people, the same as in reports.
func (q *Q) Schema(ctx context.Context, from time.Time) ([]EventSchema, error) {
	conn, projectID := q.Conn, q.Project
	src, args, err := q.source(ctx, srcOpts{from: from})
	if err != nil {
		return nil, err
	}
	rows, err := conn.Query(ctx, `
		SELECT event_name, count() AS c, uniqExact(person) AS users, min(ts), max(ts),
		       groupUniqArray(10)(event_type), groupUniqArray(10)(platform)
		FROM `+src+`
		GROUP BY event_name
		ORDER BY c DESC
		LIMIT 500`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []EventSchema{}
	index := map[string]int{}
	for rows.Next() {
		var e EventSchema
		if err := rows.Scan(&e.Name, &e.Count, &e.Users, &e.FirstSeen, &e.LastSeen, &e.EventTypes, &e.Platforms); err != nil {
			return nil, err
		}
		e.EventTypes = sortedNonEmpty(e.EventTypes)
		e.Platforms = sortedNonEmpty(e.Platforms)
		e.Sampled = min(e.Count, sampleEvents)
		e.Properties = []PropertyInfo{}
		index[e.Name] = len(out)
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}

	prows, err := conn.Query(ctx, fmt.Sprintf(`
		SELECT event_name, k, toString(JSONType(props, k)) AS t, count() AS c,
		       groupUniqArray(3)(substring(if(t = 'String', JSONExtractString(props, k), JSONExtractRaw(props, k)), 1, 60)) AS samples
		FROM (
			SELECT event_name, props FROM events
			WHERE project_id = ? AND ts >= ?
			ORDER BY event_name, ts DESC
			LIMIT %d BY event_name
		)
		ARRAY JOIN JSONExtractKeys(props) AS k
		GROUP BY event_name, k, t`, sampleEvents), projectID, from)
	if err != nil {
		return nil, err
	}
	defer prows.Close()

	byKey := map[string]*PropertyInfo{} // event\x00key → merged (a key can appear with several types)
	for prows.Next() {
		var name, key, typ string
		var count uint64
		var samples []string
		if err := prows.Scan(&name, &key, &typ, &count, &samples); err != nil {
			return nil, err
		}
		i, ok := index[name]
		if !ok {
			continue
		}
		id := name + "\x00" + key
		p := byKey[id]
		if p == nil {
			out[i].Properties = append(out[i].Properties, PropertyInfo{Key: key})
			p = &out[i].Properties[len(out[i].Properties)-1]
			byKey[id] = p
		}
		p.Types = append(p.Types, jsonKind(typ))
		p.Count += count
		for _, s := range samples {
			if len(p.Samples) < 3 {
				p.Samples = append(p.Samples, s)
			}
		}
	}
	if err := prows.Err(); err != nil {
		return nil, err
	}

	for i := range out {
		props := out[i].Properties
		for j := range props {
			if out[i].Sampled > 0 {
				props[j].Coverage = float64(props[j].Count) / float64(out[i].Sampled)
			}
		}
		sort.Slice(props, func(a, b int) bool {
			if props[a].Count != props[b].Count {
				return props[a].Count > props[b].Count
			}
			return props[a].Key < props[b].Key
		})
	}
	return out, nil
}
