package ingest

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/store"
)

const maxFlushAttempts = 3

type Batcher struct {
	conn          driver.Conn
	ch            chan event.Event
	mu            sync.Mutex
	batchSize     int
	flushInterval time.Duration
	done          chan struct{}
}

func NewBatcher(conn driver.Conn, queueSize, batchSize int, flushInterval time.Duration) *Batcher {
	return &Batcher{
		conn:          conn,
		ch:            make(chan event.Event, queueSize),
		batchSize:     batchSize,
		flushInterval: flushInterval,
		done:          make(chan struct{}),
	}
}

// Enqueue accepts all events or none, so a client retrying a rejected batch never creates partial duplicates.
func (b *Batcher) Enqueue(evs []event.Event) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cap(b.ch)-len(b.ch) < len(evs) {
		return false
	}
	for _, ev := range evs {
		b.ch <- ev
	}
	return true
}

// Run consumes events until ctx is cancelled, then drains the queue, flushes, and closes Done.
func (b *Batcher) Run(ctx context.Context) {
	defer close(b.done)
	buffer := make([]event.Event, 0, b.batchSize)
	ticker := time.NewTicker(b.flushInterval)
	defer ticker.Stop()

	flush := func() {
		if len(buffer) == 0 {
			return
		}
		b.flush(buffer)
		buffer = buffer[:0]
	}

	for {
		select {
		case ev := <-b.ch:
			buffer = append(buffer, ev)
			if len(buffer) >= b.batchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-ctx.Done():
			for {
				select {
				case ev := <-b.ch:
					buffer = append(buffer, ev)
					if len(buffer) >= b.batchSize {
						flush()
					}
				default:
					flush()
					return
				}
			}
		}
	}
}

func (b *Batcher) Done() <-chan struct{} {
	return b.done
}

func (b *Batcher) flush(buffer []event.Event) {
	backoff := 500 * time.Millisecond
	for attempt := 1; attempt <= maxFlushAttempts; attempt++ {
		err := store.FlushEvents(b.conn, buffer)
		if err == nil {
			return
		}
		log.Printf("flush attempt %d/%d of %d events failed: %v", attempt, maxFlushAttempts, len(buffer), err)
		if attempt < maxFlushAttempts {
			time.Sleep(backoff)
			backoff *= 2
		}
	}
	log.Printf("dropping %d events after %d failed flush attempts", len(buffer), maxFlushAttempts)
}
