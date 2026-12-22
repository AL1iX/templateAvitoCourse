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

type partitionWorkers struct {
	mu     sync.Mutex
	active map[int32]*partitionWorker
	all    sync.WaitGroup
}

type partitionWorker struct {
	stop context.CancelFunc
	done chan struct{}
}

func (c *Client) Run(ctx context.Context, handle func(context.Context, Record) error) error {
	defer c.workers.all.Wait()
	for ctx.Err() == nil {
		pollCtx, cancel := context.WithTimeout(ctx, c.timeout)
		fetches := c.broker.PollRecords(pollCtx, maxPollRecords)
		cancel()

		if ctx.Err() != nil {
			c.broker.AllowRebalance()
			return nil
		}
		if fetches.IsClientClosed() {
			c.broker.AllowRebalance()
			return kgo.ErrClientClosed
		}
		for _, failure := range fetches.Errors() {
			if !errors.Is(failure.Err, context.DeadlineExceeded) {
				c.logger.WarnContext(ctx, "Kafka fetch failed", "error", failure.Err)
			}
		}

		batches := make(map[int32][]*kgo.Record)
		fetches.EachRecord(func(record *kgo.Record) {
			batches[record.Partition] = append(batches[record.Partition], record)
		})
		for partition, records := range batches {
			c.workers.start(ctx, c, partition, records, handle)
		}
		c.broker.AllowRebalance()
	}
	return nil
}

func (w *partitionWorkers) start(
	ctx context.Context,
	c *Client,
	partition int32,
	records []*kgo.Record,
	handle func(context.Context, Record) error,
) {
	assignment, stop := context.WithCancel(c.brokerContext)
	worker := &partitionWorker{stop: stop, done: make(chan struct{})}
	partitions := map[string][]int32{records[0].Topic: {partition}}

	w.mu.Lock()
	c.broker.PauseFetchPartitions(partitions)
	w.active[partition] = worker
	w.mu.Unlock()

	w.all.Go(func() {
		defer close(worker.done)
		defer stop()
		c.consumePartition(ctx, assignment, records, handle)

		w.mu.Lock()
		defer w.mu.Unlock()
		if w.active[partition] == worker {
			delete(w.active, partition)
			c.broker.ResumeFetchPartitions(partitions)
		}
	})
}

func (w *partitionWorkers) revoke(_ context.Context, broker *kgo.Client, partitions map[string][]int32) {
	w.mu.Lock()
	var revoked []*partitionWorker
	for _, ids := range partitions {
		for _, id := range ids {
			if worker := w.active[id]; worker != nil {
				delete(w.active, id)
				worker.stop()
				revoked = append(revoked, worker)
			}
		}
	}
	w.mu.Unlock()

	for _, worker := range revoked {
		<-worker.done
	}
	broker.ResumeFetchPartitions(partitions)
}

func (c *Client) consumePartition(
	ctx, assignment context.Context,
	records []*kgo.Record,
	handle func(context.Context, Record) error,
) {
	for _, record := range records {
		if ctx.Err() != nil || assignment.Err() != nil {
			return
		}
		if err := c.consumeRecord(ctx, assignment, record, handle); err != nil {
			c.logUncommitted(ctx, record, err)
			select {
			case <-ctx.Done():
			case <-assignment.Done():
			}
			return
		}
	}
}

func (c *Client) logUncommitted(ctx context.Context, record *kgo.Record, err error) {
	c.logger.ErrorContext(ctx, "Kafka command left uncommitted", "error", err,
		"topic", record.Topic, "partition", record.Partition, "offset", record.Offset)
}

func (c *Client) retry(
	ctx, assignment context.Context,
	record *kgo.Record,
	err error,
	attempt func() error,
) error {
	for err != nil && ctx.Err() == nil && assignment.Err() == nil {
		c.logUncommitted(ctx, record, err)
		if !waitForPartitionRetry(ctx, assignment, c.timeout) {
			break
		}
		err = attempt()
	}
	return err
}

func waitForPartitionRetry(ctx, assignment context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-assignment.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (c *Client) consumeRecord(ctx, assignment context.Context, record *kgo.Record, handle func(context.Context, Record) error) error {
	workCtx, stopWork := context.WithCancel(context.WithoutCancel(ctx))
	defer stopWork()
	stopCallback := context.AfterFunc(assignment, stopWork)
	defer stopCallback()
	headers := headerCarrier(record.Headers)
	workCtx = c.propagator.Extract(workCtx, &headers)
	workCtx, span := c.tracer.Start(workCtx, "consume", trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(attribute.String("messaging.destination.name", record.Topic)))
	defer span.End()
	err := handle(workCtx, Record{
		Topic: record.Topic, Key: record.Key, Value: record.Value, Headers: record.Headers,
		Partition: record.Partition, Offset: record.Offset,
	})
	if err != nil {
		var delivery interface{ RetryDelivery(context.Context) error }
		if errors.As(err, &delivery) {
			err = c.retry(ctx, assignment, record, err, func() error { return delivery.RetryDelivery(workCtx) })
		}
	}
	if err == nil {
		commit := func() error {
			commitCtx, cancel := context.WithTimeout(workCtx, c.timeout)
			defer cancel()
			return c.broker.CommitRecords(commitCtx, record)
		}
		err = c.retry(ctx, assignment, record, commit(), commit)
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "consume failed")
	}
	return err
}
