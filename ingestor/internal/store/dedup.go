package store

import (
	"context"
	"log"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
)

// Dedup model
//
// Delivery is at-least-once (SDK retries after a timeout, worker crash between insert and offset
// commit). An event is a duplicate when its (project_id, event_id) already exists. Duplicates carry
// the same time_stamp, so the existence check is bounded to the batch's [min ts, max ts] window,
// which prunes partitions, and the bloom-filter index on event_id prunes granules inside them.
//
// Known gap: two workers inserting the same event at the same instant (only possible across a
// consumer-group rebalance) can both pass the check. Events for a project share one partition, so
// this is rare and bounded to the rebalance window.
//
// On a ClickHouse cluster every worker writes to and checks against the same replica (the first that answers,
// see DBConnect), so the check sees what was just written. Only while switching to another replica can it miss
// events the first one had not yet copied over: a retry in that moment may store a duplicate.

type eventKey struct{ project, id string }

// dedupInBatch drops repeats within one batch, keeping the first occurrence.
func dedupInBatch(events []event.Event) []event.Event {
	seen := make(map[eventKey]struct{}, len(events))
	out := events[:0:0]
	for _, ev := range events {
		k := eventKey{ev.ProjectID, ev.EventID}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, ev)
	}
	return out
}

// effectiveTime mirrors FlushEvents: a missing timestamp is stored as "now".
func effectiveTime(ev event.Event, now time.Time) time.Time {
	if ev.TimeStamp.IsZero() {
		return now
	}
	return ev.TimeStamp
}

// lookupChunk bounds how many ids go into one existence query. A batch can hold tens of thousands of events
// (the worker batches Kafka records, and one record carries up to 500 events); ids are at most 128 bytes, so
// 1000 ids keep each query near 130 KB, well under ClickHouse's 256 KB max_query_size.
const lookupChunk = 1000

// chunks splits events into consecutive slices of at most n.
func chunks(events []event.Event, n int) [][]event.Event {
	var out [][]event.Event
	for len(events) > n {
		out = append(out, events[:n])
		events = events[n:]
	}
	if len(events) > 0 {
		out = append(out, events)
	}
	return out
}

// existingKeys returns which of the batch's events are already stored.
func existingKeys(ctx context.Context, conn driver.Conn, events []event.Event, now time.Time) (map[eventKey]struct{}, error) {
	found := make(map[eventKey]struct{})
	for _, part := range chunks(events, lookupChunk) {
		if err := existingChunk(ctx, conn, part, now, found); err != nil {
			return nil, err
		}
	}
	return found, nil
}

// existingChunk looks up one chunk, bounded to that chunk's own time window.
func existingChunk(ctx context.Context, conn driver.Conn, events []event.Event, now time.Time, found map[eventKey]struct{}) error {
	minTs, maxTs := effectiveTime(events[0], now), effectiveTime(events[0], now)
	ids := make([]string, 0, len(events))
	for _, ev := range events {
		t := effectiveTime(ev, now)
		if t.Before(minTs) {
			minTs = t
		}
		if t.After(maxTs) {
			maxTs = t
		}
		ids = append(ids, ev.EventID)
	}

	rows, err := conn.Query(ctx,
		`SELECT project_id, event_id FROM events WHERE ts >= ? AND ts <= ? AND event_id IN ?`,
		minTs.Add(-time.Second), maxTs.Add(time.Second), ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k eventKey
		if err := rows.Scan(&k.project, &k.id); err != nil {
			return err
		}
		found[k] = struct{}{}
	}
	return rows.Err()
}

// InsertNew inserts only events not already stored and returns how many were inserted and dropped.
// Safe to retry as a whole: if an earlier attempt actually landed, the retry finds those events and skips them.
func InsertNew(ctx context.Context, conn driver.Conn, events []event.Event) (inserted, dropped int, err error) {
	if len(events) == 0 {
		return 0, 0, nil
	}
	unique := dedupInBatch(events)
	dropped = len(events) - len(unique)

	qctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	found, err := existingKeys(qctx, conn, unique, time.Now().UTC())
	if err != nil {
		return 0, 0, err
	}
	fresh := unique[:0:0]
	for _, ev := range unique {
		if _, exists := found[eventKey{ev.ProjectID, ev.EventID}]; exists {
			dropped++
			continue
		}
		fresh = append(fresh, ev)
	}

	if len(fresh) > 0 {
		if err := FlushEvents(conn, fresh); err != nil {
			return 0, 0, err
		}
	}
	if dropped > 0 {
		log.Printf("dedup: dropped %d duplicate event(s), inserted %d", dropped, len(fresh))
	}
	return len(fresh), dropped, nil
}
