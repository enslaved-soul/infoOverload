package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
)

// Consumer reads event batches from Redpanda. Offsets are committed only via Commit.
type Consumer struct {
	client *kgo.Client
}

// extra carries the login and TLS options (AuthOpts).
func NewConsumer(brokers []string, topic, group string, extra ...kgo.Opt) (*Consumer, error) {
	client, err := kgo.NewClient(append([]kgo.Opt{
		kgo.SeedBrokers(brokers...),
		kgo.ConsumerGroup(group),
		kgo.ConsumeTopics(topic),
		kgo.DisableAutoCommit(),
		kgo.FetchMaxWait(500 * time.Millisecond),
	}, extra...)...)
	if err != nil {
		return nil, fmt.Errorf("kafka consumer: %w", err)
	}
	return &Consumer{client: client}, nil
}

// Poll returns decoded events and the records they came from (for later Commit).
// Blocks until ctx is done, at least one record arrives, or the fetch wait elapses.
func (c *Consumer) Poll(ctx context.Context) (events []event.Event, records []*kgo.Record, err error) {
	fetches := c.client.PollFetches(ctx)
	if errs := fetches.Errors(); len(errs) > 0 {
		// Context cancel during shutdown is expected.
		for _, e := range errs {
			if e.Err == ctx.Err() || e.Err == context.Canceled {
				return nil, nil, ctx.Err()
			}
		}
		return nil, nil, fmt.Errorf("kafka poll: %v", errs[0].Err)
	}

	fetches.EachRecord(func(r *kgo.Record) {
		records = append(records, r)
		var batch []event.Event
		if err := json.Unmarshal(r.Value, &batch); err != nil {
			// Single-event messages are not expected, but tolerate a lone object for robustness.
			var one event.Event
			if err2 := json.Unmarshal(r.Value, &one); err2 != nil {
				log.Printf("skipping undecodable record at %s/%d@%d: %v", r.Topic, r.Partition, r.Offset, err)
				return
			}
			batch = []event.Event{one}
		}
		events = append(events, batch...)
	})
	return events, records, nil
}

func (c *Consumer) Commit(ctx context.Context, records []*kgo.Record) error {
	if len(records) == 0 {
		return nil
	}
	return c.client.CommitRecords(ctx, records...)
}

func (c *Consumer) Close() {
	c.client.Close()
}
