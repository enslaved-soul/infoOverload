package ingest

import (
	"context"
	"log"
	"time"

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
	backoff := 500 * time.Millisecond
	var err error
	for attempt := 1; attempt <= maxFlushAttempts; attempt++ {
		if ctx.Err() != nil && attempt > 1 {
			return ctx.Err()
		}
		_, _, err = store.InsertNew(ctx, w.conn, buffer)
		if err == nil {
			return nil
		}
		log.Printf("flush attempt %d/%d of %d events failed: %v", attempt, maxFlushAttempts, len(buffer), err)
		if attempt < maxFlushAttempts {
			time.Sleep(backoff)
			backoff *= 2
		}
	}
	return err
}
