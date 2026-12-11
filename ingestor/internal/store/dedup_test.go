package store

import (
	"testing"
	"time"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
)

func TestDedupInBatch(t *testing.T) {
	in := []event.Event{
		{ProjectID: "p1", EventID: "a", EventName: "first"},
		{ProjectID: "p1", EventID: "a", EventName: "second"}, // same project+id: dropped
		{ProjectID: "p2", EventID: "a", EventName: "other"},  // same id, other project: kept
		{ProjectID: "p1", EventID: "b", EventName: "third"},
	}
	out := dedupInBatch(in)
	if len(out) != 3 || out[0].EventName != "first" || out[1].EventName != "other" || out[2].EventName != "third" {
		t.Fatalf("unexpected result: %+v", out)
	}
}

func TestEffectiveTimeFallsBackToNow(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if got := effectiveTime(event.Event{}, now); !got.Equal(now) {
		t.Fatalf("got %v", got)
	}
	ts := now.Add(-time.Hour)
	if got := effectiveTime(event.Event{TimeStamp: ts}, now); !got.Equal(ts) {
		t.Fatalf("got %v", got)
	}
}

func TestChunksKeepOrderAndBound(t *testing.T) {
	evs := make([]event.Event, 2501)
	for i := range evs {
		evs[i].EventID = string(rune('a' + i%26))
	}
	parts := chunks(evs, 1000)
	if len(parts) != 3 || len(parts[0]) != 1000 || len(parts[1]) != 1000 || len(parts[2]) != 501 {
		t.Fatalf("sizes: %d parts", len(parts))
	}
	if &parts[1][0] != &evs[1000] || &parts[2][500] != &evs[2500] {
		t.Fatal("chunks must be consecutive views of the input")
	}
	if len(chunks(nil, 1000)) != 0 || len(chunks(evs[:5], 1000)) != 1 {
		t.Fatal("edge cases")
	}
}
