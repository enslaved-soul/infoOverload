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
