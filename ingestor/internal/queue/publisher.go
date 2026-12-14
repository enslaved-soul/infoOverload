package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/enslaved-soul/infoOverload/ingestor/internal/event"
)

// Publisher writes event batches to Redpanda/Kafka. One Kafka message per HTTP batch.
type Publisher struct {
	client *kgo.Client
	topic  string
}

// extra carries the login and TLS options (AuthOpts). Acks from all in-sync replicas: with a replicated topic,
// an event the API accepted survives losing a broker.
func NewPublisher(brokers []string, topic string, extra ...kgo.Opt) (*Publisher, error) {
	client, err := kgo.NewClient(append([]kgo.Opt{
		kgo.SeedBrokers(brokers...),
		kgo.DefaultProduceTopic(topic),
		kgo.RequiredAcks(kgo.AllISRAcks()),
		kgo.ProducerBatchCompression(kgo.SnappyCompression()),
		kgo.RecordRetries(5),
		kgo.ProduceRequestTimeout(10 * time.Second),
	}, extra...)...)
	if err != nil {
		return nil, fmt.Errorf("kafka publisher: %w", err)
	}
	return &Publisher{client: client, topic: topic}, nil
}

func (p *Publisher) Publish(ctx context.Context, projectID string, events []event.Event) error {
	if len(events) == 0 {
		return nil
	}
	value, err := json.Marshal(events)
	if err != nil {
		return err
	}
	res := p.client.ProduceSync(ctx, &kgo.Record{
		Topic: p.topic,
		Key:   []byte(projectID),
		Value: value,
	})
	return res.FirstErr()
}

func (p *Publisher) Close() {
	p.client.Close()
}
