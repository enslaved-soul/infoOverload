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

func NewPublisher(brokers []string, topic string) (*Publisher, error) {
	client, err := kgo.NewClient(
		kgo.SeedBrokers(brokers...),
		kgo.DefaultProduceTopic(topic),
		kgo.RequiredAcks(kgo.AllISRAcks()),
		kgo.ProducerBatchCompression(kgo.SnappyCompression()),
		kgo.RecordRetries(5),
		kgo.ProduceRequestTimeout(10*time.Second),
	)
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
