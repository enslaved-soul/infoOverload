package ingest

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/queue"
	"github.com/enslaved-soul/infoOverload/ingestor/internal/store"
)

const maxFlushAttempts = 3

// Worker consumes Kafka batches, inserts into ClickHouse, then commits offsets.
type Worker struct {
	consumer      *queue.Consumer
	conn          driver.Conn
	batchSize     int
	flushInterval time.Duration
}

func NewWorker(consumer *queue.Consumer, conn driver.Conn, batchSize int, flushInterval time.Duration) *Worker {
	return &Worker{
		consumer:      consumer,
		conn:          conn,
		batchSize:     batchSize,
		flushInterval: flushInterval,
	}
}

func (w *Worker) Run(ctx context.Context) {
	buffer := make([]event.Event, 0, w.batchSize)
	pending := make([]*kgo.Record, 0, 64)
	ticker := time.NewTicker(w.flushInterval)
	defer ticker.Stop()

	flush := func() bool {
		if len(buffer) == 0 {
			return true
		}
		if err := w.flushWithRetry(ctx, buffer); err != nil {
			log.Printf("flush failed after retries; not committing %d records: %v", len(pending), err)
			return false
		}
		commitCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := w.consumer.Commit(commitCtx, pending); err != nil {
			log.Printf("commit failed after successful flush (duplicates possible on redelivery): %v", err)
		}
		buffer = buffer[:0]
		pending = pending[:0]
		return true
	}

	for {
		select {
		case <-ctx.Done():
			_ = flush()
			return
		case <-ticker.C:
			if !flush() {
				continue
			}
		default:
		}

		pollCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		events, records, err := w.consumer.Poll(pollCtx)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				_ = flush()
				return
			}
			if err != context.DeadlineExceeded && err != context.Canceled {
				log.Printf("poll error: %v", err)
				time.Sleep(time.Second)
			}
			continue
		}
		if len(events) == 0 {
			continue
		}

		buffer = append(buffer, events...)
		pending = append(pending, records...)
		if len(buffer) >= w.batchSize {
			for !flush() {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}
	}
}

func (w *Worker) flushWithRetry(ctx context.Context, buffer []event.Event) error {
	return w.insert(ctx, buffer, insertNew)
}

// insertNew is the real insert; tests swap it out.
var insertNew = func(ctx context.Context, conn driver.Conn, evs []event.Event) error {
	_, _, err := store.InsertNew(ctx, conn, evs)
	return err
}

// insert writes buffer, retrying transient failures. When ClickHouse rejects the data itself, retrying
// can never succeed and would stall this partition forever, so the batch is split in halves until the
// rejected events are isolated; those are logged and skipped, everything else goes in. InsertNew skips
// event ids already stored, so halves that went in before a later failure aren't duplicated on retry.
func (w *Worker) insert(ctx context.Context, buffer []event.Event, do func(context.Context, driver.Conn, []event.Event) error) error {
	backoff := 500 * time.Millisecond
	var err error
	for attempt := 1; attempt <= maxFlushAttempts; attempt++ {
		if ctx.Err() != nil && attempt > 1 {
			return ctx.Err()
		}
		if err = do(ctx, w.conn, buffer); err == nil {
			return nil
		}
		if rejected(err) {
			break
		}
		log.Printf("flush attempt %d/%d of %d events failed: %v", attempt, maxFlushAttempts, len(buffer), err)
		if attempt < maxFlushAttempts {
			time.Sleep(backoff)
			backoff *= 2
		}
	}
	if !rejected(err) {
		return err
	}
	if len(buffer) == 1 {
		ev := buffer[0]
		log.Printf("dropping event %s (project %s, %q at %s): ClickHouse rejected it: %v",
			ev.EventID, ev.ProjectID, ev.EventName, ev.TimeStamp.Format(time.RFC3339), err)
		return nil
	}
	mid := len(buffer) / 2
	log.Printf("ClickHouse rejected a batch of %d events (%v); retrying it in halves", len(buffer), err)
	if err := w.insert(ctx, buffer[:mid], do); err != nil {
		return err
	}
	return w.insert(ctx, buffer[mid:], do)
}

// transientCodes are ClickHouse errors that can succeed on retry (load, memory, network, replication).
var transientCodes = map[int32]bool{
	3: true, 159: true, 160: true, 164: true, 202: true, 203: true, 209: true, 210: true, 241: true,
	242: true, 252: true, 285: true, 319: true, 394: true, 425: true, 999: true,
}

// rejected reports whether ClickHouse refused the data itself (an exception that isn't load- or
// network-related). Connection errors and timeouts aren't exceptions, so they count as transient.
func rejected(err error) bool {
	var ex *clickhouse.Exception
	if !errors.As(err, &ex) {
		return false
	}
	// 252 is both "too many parts" (merges are behind: wait) and "too many partitions for a single INSERT
	// block" (the batch spans too many days: it will never fit, but halves will).
	if ex.Code == 252 && strings.Contains(ex.Message, "partitions for single INSERT") {
		return true
	}
	return !transientCodes[ex.Code]
}
