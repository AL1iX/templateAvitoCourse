package kafka

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

type Header = kgo.RecordHeader

type Record struct {
	Topic     string
	Key       []byte
	Value     []byte
	Headers   []Header
	Partition int32
	Offset    int64
}

type Client struct {
	broker          *kgo.Client
	brokerContext   context.Context
	stopBroker      context.CancelFunc
	closeOnce       sync.Once
	workers         *partitionWorkers
	timeout         time.Duration
	logger          *slog.Logger
	tracer          trace.Tracer
	propagator      propagation.TextMapPropagator
	publishDuration metric.Float64Histogram
}

func New(
	ctx context.Context,
	brokers []string,
	group, commandsTopic string,
	timeout time.Duration,
	meter metric.Meter,
	tracer trace.Tracer,
	propagator propagation.TextMapPropagator,
	logger *slog.Logger,
) (*Client, error) {
	publishDuration, err := meter.Float64Histogram("messaging.publish.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("register Kafka publish duration: %w", err)
	}
	brokerCtx, stopBroker := context.WithCancel(context.WithoutCancel(ctx))
	workers := &partitionWorkers{active: make(map[int32]*partitionWorker)}
	broker, err := kgo.NewClient(
		kgo.WithContext(brokerCtx),
		kgo.SeedBrokers(brokers...),
		kgo.ConsumerGroup(group),
		kgo.ConsumeTopics(commandsTopic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
		kgo.DisableAutoCommit(),
		kgo.BlockRebalanceOnPoll(),
		kgo.OnPartitionsRevoked(workers.revoke),
		kgo.OnPartitionsLost(workers.revoke),
		kgo.DialTimeout(timeout),
		kgo.RecordDeliveryTimeout(max(timeout, time.Second)),
	)
	if err != nil {
		stopBroker()
		return nil, fmt.Errorf("create Kafka client: %w", err)
	}
	admin := kadm.NewClient(broker)
	_, err = meter.Int64ObservableGauge("tripgo.consumer.lag", metric.WithInt64Callback(
		func(ctx context.Context, observer metric.Int64Observer) error {
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			groups, err := admin.Lag(ctx, group)
			if err != nil {
				logger.DebugContext(ctx, "read Kafka group lag failed", "error", err)
				return nil
			}
			lag, ok := groups[group]
			if !ok || lag.Error() != nil || len(lag.Lag[commandsTopic]) == 0 {
				return nil
			}
			var total int64
			for _, partition := range lag.Lag[commandsTopic] {
				if partition.Err != nil || partition.Lag < 0 {
					return nil
				}
				total += partition.Lag
			}
			observer.Observe(total)
			return nil
		},
	))
	if err != nil {
		stopBroker()
		broker.Close()
		return nil, fmt.Errorf("register Kafka group lag: %w", err)
	}
	return &Client{
		broker: broker, brokerContext: brokerCtx, stopBroker: stopBroker, workers: workers,
		timeout: timeout, logger: logger, tracer: tracer,
		propagator: propagator, publishDuration: publishDuration,
	}, nil
}

func (c *Client) Publish(ctx context.Context, record Record) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	destination := attribute.String("messaging.destination.name", record.Topic)
	ctx, span := c.tracer.Start(ctx, "publish", trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(destination))
	defer span.End()
	startedAt := time.Now()

	headers := make(headerCarrier, len(record.Headers))
	for i, header := range record.Headers {
		headers[i] = Header{Key: header.Key, Value: bytes.Clone(header.Value)}
	}
	c.propagator.Inject(ctx, &headers)
	result := make(chan error, 1)
	c.broker.Produce(ctx, &kgo.Record{
		Topic: record.Topic, Key: bytes.Clone(record.Key), Value: bytes.Clone(record.Value), Headers: headers,
	}, func(_ *kgo.Record, err error) {
		result <- err
	})
	var err error
	select {
	case err = <-result:
	case <-ctx.Done():
		err = ctx.Err()
	}
	c.publishDuration.Record(ctx, time.Since(startedAt).Seconds(), metric.WithAttributes(destination))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "publish failed")
		return fmt.Errorf("publish to %s: %w", record.Topic, err)
	}
	return nil
}

func (c *Client) Close(ctx context.Context) {
	c.closeOnce.Do(func() {
		c.broker.AllowRebalance()
		ctx, cancel := context.WithTimeout(ctx, c.timeout)
		defer cancel()
		_ = c.broker.LeaveGroupContext(ctx)
		c.stopBroker()
		c.broker.Close()
	})
}

type headerCarrier []Header

func (h *headerCarrier) Get(key string) string {
	for _, header := range *h {
		if header.Key == key {
			return string(header.Value)
		}
	}
	return ""
}

func (h *headerCarrier) Set(key, value string) {
	*h = slices.DeleteFunc(*h, func(header Header) bool { return header.Key == key })
	*h = append(*h, Header{Key: key, Value: []byte(value)})
}

func (h *headerCarrier) Keys() []string {
	keys := make([]string, 0, len(*h))
	for _, header := range *h {
		keys = append(keys, header.Key)
	}
	return keys
}
