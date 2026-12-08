package tripcommands

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/AL1iX/templateAvitoCourse/internal/infra/kafka"
)

type Consumer struct {
	creator  creator
	broker   publisher
	dlqTopic string
	consumed metric.Int64Counter
	logger   *slog.Logger
}

func New(creator creator, broker publisher, dlqTopic string, meter metric.Meter, logger *slog.Logger) (*Consumer, error) {
	consumed, err := meter.Int64Counter("tripgo.commands.consumed")
	if err != nil {
		return nil, fmt.Errorf("register Kafka commands counter: %w", err)
	}
	return &Consumer{creator: creator, broker: broker, dlqTopic: dlqTopic, consumed: consumed, logger: logger}, nil
}

func (c *Consumer) Handle(ctx context.Context, record kafka.Record) error {
	commandID, input, err := decode(record.Value)
	if err != nil {
		return c.deadLetter(ctx, record, "invalid_command", err)
	}
	duplicate, err := c.creator.Execute(ctx, commandID, input)
	if err != nil {
		return c.deadLetter(ctx, record, "processing_failed", err)
	}
	result := "ok"
	if duplicate {
		result = "duplicate"
	}
	c.consumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	return nil
}

func (c *Consumer) deadLetter(ctx context.Context, record kafka.Record, reason string, cause error) error {
	details := []kafka.Header{
		{Key: "dlq.reason", Value: []byte(reason)},
		{Key: "dlq.error", Value: []byte(cause.Error())},
		{Key: "dlq.original_topic", Value: []byte(record.Topic)},
		{Key: "dlq.original_partition", Value: strconv.AppendInt(nil, int64(record.Partition), 10)},
		{Key: "dlq.original_offset", Value: strconv.AppendInt(nil, record.Offset, 10)},
		{Key: "dlq.occurred_at", Value: time.Now().UTC().AppendFormat(nil, time.RFC3339Nano)},
	}
	headers := append(append([]kafka.Header(nil), record.Headers...), details...)
	if err := c.broker.Publish(ctx, kafka.Record{
		Topic: c.dlqTopic, Key: record.Key, Value: record.Value, Headers: headers,
	}); err != nil {
		return fmt.Errorf("publish command to DLQ: %w", err)
	}
	c.logger.ErrorContext(ctx, "Kafka command sent to DLQ", "reason", reason,
		"topic", record.Topic, "partition", record.Partition, "offset", record.Offset)
	c.consumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "dlq")))
	return nil
}
