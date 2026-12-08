package kafka

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const maxPollRecords = 16

func (c *Client) Run(ctx context.Context, handle func(context.Context, Record) error) error {
	pausedUntil := make(map[int32]time.Time)
	for ctx.Err() == nil {
		pollCtx, cancel := context.WithTimeout(ctx, c.resumePartitions(pausedUntil))
		fetches := c.broker.PollRecords(pollCtx, maxPollRecords)
		cancel()
		if fetches.IsClientClosed() {
			return kgo.ErrClientClosed
		}
		if ctx.Err() == nil {
			for _, failure := range fetches.Errors() {
				if !errors.Is(failure.Err, context.DeadlineExceeded) {
					c.logger.WarnContext(ctx, "Kafka fetch failed", "error", failure.Err)
				}
			}
			partitions := c.consumeFetches(ctx, fetches, handle)
			if len(partitions) != 0 {
				c.broker.PauseFetchPartitions(map[string][]int32{c.commandsTopic: partitions})
				resumeAt := time.Now().Add(c.timeout)
				for _, partition := range partitions {
					pausedUntil[partition] = resumeAt
				}
			}
		}
		c.broker.AllowRebalance()
	}
	return nil
}

func (c *Client) resumePartitions(pausedUntil map[int32]time.Time) time.Duration {
	now := time.Now()
	pollFor := c.timeout
	var ready []int32
	for partition, until := range pausedUntil {
		remaining := until.Sub(now)
		if remaining <= 0 {
			delete(pausedUntil, partition)
			ready = append(ready, partition)
			continue
		}
		pollFor = min(pollFor, remaining)
	}
	if len(ready) != 0 {
		c.broker.ResumeFetchPartitions(map[string][]int32{c.commandsTopic: ready})
	}
	return pollFor
}

func (c *Client) consumeFetches(ctx context.Context, fetches kgo.Fetches, handle func(context.Context, Record) error) []int32 {
	partitions := make(map[int32][]*kgo.Record)
	fetches.EachRecord(func(record *kgo.Record) {
		partitions[record.Partition] = append(partitions[record.Partition], record)
	})

	rewinds := make(chan *kgo.Record, len(partitions))
	var workers sync.WaitGroup
	for _, records := range partitions {
		workers.Go(func() {
			for _, record := range records {
				if ctx.Err() != nil {
					return
				}
				if err := c.consumeRecord(ctx, record, handle); err != nil {
					c.logger.ErrorContext(ctx, "Kafka command left uncommitted", "error", err,
						"topic", record.Topic, "partition", record.Partition, "offset", record.Offset)
					rewinds <- record
					return
				}
			}
		})
	}
	workers.Wait()
	close(rewinds)

	offsets := make(map[string]map[int32]kgo.EpochOffset)
	failed := make([]int32, 0, len(rewinds))
	for record := range rewinds {
		if offsets[record.Topic] == nil {
			offsets[record.Topic] = make(map[int32]kgo.EpochOffset)
		}
		offsets[record.Topic][record.Partition] = kgo.EpochOffset{Epoch: record.LeaderEpoch, Offset: record.Offset}
		failed = append(failed, record.Partition)
	}
	if len(offsets) != 0 {
		c.broker.SetOffsets(offsets)
	}
	return failed
}

func (c *Client) consumeRecord(ctx context.Context, record *kgo.Record, handle func(context.Context, Record) error) error {
	workCtx, stopWork := context.WithCancel(context.WithoutCancel(ctx))
	defer stopWork()
	stopCallback := context.AfterFunc(c.brokerContext, stopWork)
	defer stopCallback()
	handleCtx, cancel := context.WithTimeout(workCtx, 2*c.timeout)
	defer cancel()
	headers := headerCarrier(record.Headers)
	handleCtx = c.propagator.Extract(handleCtx, &headers)
	handleCtx, span := c.tracer.Start(handleCtx, "consume", trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(attribute.String("messaging.destination.name", record.Topic)))
	defer span.End()
	err := handle(handleCtx, Record{
		Topic: record.Topic, Key: record.Key, Value: record.Value, Headers: record.Headers,
		Partition: record.Partition, Offset: record.Offset,
	})
	if err == nil {
		commitCtx, cancel := context.WithTimeout(workCtx, c.timeout)
		err = c.broker.CommitRecords(commitCtx, record)
		cancel()
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "consume failed")
	}
	return err
}
