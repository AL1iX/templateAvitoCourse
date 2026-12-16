package tripcommands

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	"github.com/AL1iX/templateAvitoCourse/internal/infra/kafka"
)

const invalidCommand = "invalid_command"

type Consumer struct {
	creator           creator
	broker            publisher
	dlqTopic          string
	processingTimeout time.Duration
	consumed          metric.Int64Counter
	logger            *slog.Logger
}

func New(creator creator, broker publisher, dlqTopic string, processingTimeout time.Duration,
	meter metric.Meter, logger *slog.Logger,
) (*Consumer, error) {
	consumed, err := meter.Int64Counter("tripgo.commands.consumed")
	if err != nil {
		return nil, fmt.Errorf("register Kafka commands counter: %w", err)
	}
	return &Consumer{
		creator: creator, broker: broker, dlqTopic: dlqTopic, processingTimeout: processingTimeout,
		consumed: consumed, logger: logger,
	}, nil
}

func (c *Consumer) Handle(ctx context.Context, record kafka.Record) error {
	commandID, input, err := decode(record.Value)
	if err != nil {
		return c.deadLetter(ctx, record, invalidCommand, err)
	}
	processingCtx, cancel := context.WithTimeout(ctx, c.processingTimeout)
	duplicate, err := c.creator.Execute(processingCtx, commandID, input)
	cancel()
	if err != nil {
		return c.deadLetter(ctx, record, failureReason(err), err)
	}
	result := "ok"
	if duplicate {
		result = "duplicate"
	}
	c.consumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	return nil
}

func failureReason(err error) string {
	var validation *trip.ValidationError
	switch {
	case errors.Is(err, trip.ErrDriverBusy):
		return "driver_busy"
	case errors.As(err, &validation):
		return invalidCommand
	default:
		return "processing_failed"
	}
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
	message := kafka.Record{Topic: c.dlqTopic, Key: record.Key, Value: record.Value, Headers: headers}
	deliver := func(ctx context.Context) error {
		if err := c.broker.Publish(ctx, message); err != nil {
			return fmt.Errorf("publish command to DLQ: %w", err)
		}
		c.logger.ErrorContext(ctx, "Kafka command sent to DLQ", "reason", reason,
			"topic", record.Topic, "partition", record.Partition, "offset", record.Offset)
		c.consumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "dlq")))
		return nil
	}
	if err := deliver(ctx); err != nil {
		return &deliveryError{error: err, retry: deliver}
	}
	return nil
}

type deliveryError struct {
	error
	retry func(context.Context) error
}

func (e *deliveryError) Unwrap() error { return e.error }

func (e *deliveryError) RetryDelivery(ctx context.Context) error {
	return e.retry(ctx)
}
