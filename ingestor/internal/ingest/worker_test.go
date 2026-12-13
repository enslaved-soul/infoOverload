package ingest

import (
	"context"
	"errors"
	"testing"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
)

func evs(ids ...string) []event.Event {
	out := make([]event.Event, len(ids))
	for i, id := range ids {
		out[i] = event.Event{EventID: id, EventName: "e"}
	}
	return out
}

// A batch ClickHouse rejects because of one bad event is split until only that event is skipped.
func TestRejectedBatchIsolatesBadEvents(t *testing.T) {
	stored := map[string]bool{}
	calls := 0
	do := func(_ context.Context, _ driver.Conn, b []event.Event) error {
		calls++
		for _, e := range b {
			if e.EventID == "bad" {
				return &clickhouse.Exception{Code: 27, Message: "cannot parse input"}
			}
		}
		for _, e := range b {
			stored[e.EventID] = true
		}
		return nil
	}
	w := &Worker{}
	if err := w.insert(context.Background(), evs("a", "b", "bad", "c", "d", "e", "f"), do); err != nil {
		t.Fatalf("insert: %v", err)
	}
	for _, id := range []string{"a", "b", "c", "d", "e", "f"} {
		if !stored[id] {
			t.Errorf("%s was not stored", id)
		}
	}
	if stored["bad"] {
		t.Error("bad event stored")
	}
	if calls > 12 {
		t.Errorf("%d insert calls; splitting should take about 2·log2(n)", calls)
	}
}

// Network errors and load-related exceptions are retried, not split, and still fail the flush.
func TestTransientErrorsAreNotSplit(t *testing.T) {
	for _, err := range []error{errors.New("connection reset"), &clickhouse.Exception{Code: 241, Message: "memory limit"}} {
		var sizes []int
		do := func(_ context.Context, _ driver.Conn, b []event.Event) error {
			sizes = append(sizes, len(b))
			return err
		}
		w := &Worker{}
		if got := w.insert(context.Background(), evs("a", "b", "c", "d"), do); got == nil {
			t.Fatalf("%v: insert succeeded", err)
		}
		for _, n := range sizes {
			if n != 4 {
				t.Fatalf("%v: batch was split (sizes %v)", err, sizes)
			}
		}
		if len(sizes) != maxFlushAttempts {
			t.Errorf("%v: %d attempts, want %d", err, len(sizes), maxFlushAttempts)
		}
	}
}

func TestTooManyPartitionsIsSplit(t *testing.T) {
	// ClickHouse's real message for an insert spanning more than max_partitions_per_insert_block days.
	tooMany := &clickhouse.Exception{Code: 252, Message: "Too many partitions for single INSERT block (more than 100). The limit is controlled by 'max_partitions_per_insert_block' setting."}
	if !rejected(tooMany) {
		t.Fatal("too many partitions per insert should split the batch")
	}
	if rejected(&clickhouse.Exception{Code: 252, Message: "Too many parts (3001 with average size of 1.00 KiB) in table 'default.events'. Merges are processing significantly slower than inserts"}) {
		t.Fatal("too many parts (merge backpressure) should be retried, not split")
	}
	stored := 0
	do := func(_ context.Context, _ driver.Conn, b []event.Event) error {
		if len(b) > 2 {
			return tooMany
		}
		stored += len(b)
		return nil
	}
	if err := (&Worker{}).insert(context.Background(), evs("a", "b", "c", "d", "e", "f", "g"), do); err != nil || stored != 7 {
		t.Fatalf("err=%v stored=%d, want all 7 in smaller inserts", err, stored)
	}
}
