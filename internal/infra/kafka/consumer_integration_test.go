//go:build integration

package kafka

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
)

type testDeliveryError struct {
	deliver func()
}

func (e testDeliveryError) Error() string { return "initial DLQ delivery failed" }

func (e testDeliveryError) RetryDelivery(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e.deliver()
	return nil
}

func TestSlowPartitionDoesNotBlockPollingAnotherPartition(t *testing.T) {
	const slowBatchSize = 2*maxPollRecords + 1
	brokers := strings.Split(os.Getenv("BROKER_BROKERS"), ",")
	require.NotEmpty(t, brokers[0], "run make test-integration to load broker settings")
	testCtx, cancelTest := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancelTest()
	topic := "tripgo-partition-it-" + uuid.NewString()
	producer, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.RecordPartitioner(kgo.ManualPartitioner()))
	require.NoError(t, err)
	t.Cleanup(producer.Close)
	admin := kadm.NewClient(producer)
	created, err := admin.CreateTopics(testCtx, 2, 1, nil, topic)
	require.NoError(t, err)
	require.NoError(t, created.Error())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		_, _ = admin.DeleteGroup(ctx, topic)
		_, err := admin.DeleteTopics(ctx, topic)
		require.NoError(t, err)
	})

	batch := make([]*kgo.Record, slowBatchSize)
	for i := range batch {
		batch[i] = &kgo.Record{Topic: topic, Partition: 0}
	}
	require.NoError(t, producer.ProduceSync(testCtx, batch...).FirstErr())

	broker, err := New(testCtx, brokers, topic, topic, 5*time.Second, metricnoop.NewMeterProvider().Meter("partition"),
		tracenoop.NewTracerProvider().Tracer("partition"), propagation.TraceContext{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	ctx, stop := context.WithCancel(testCtx)
	slowStarted := make(chan struct{})
	slowRelease := make(chan struct{})
	slowOffsets := make(chan int64, slowBatchSize)
	fastSeen := make(chan struct{})
	fastDelivered := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- broker.Run(ctx, func(ctx context.Context, record Record) error {
			switch record.Partition {
			case 0:
				if record.Offset != 0 {
					slowOffsets <- record.Offset
					return nil
				}
				close(slowStarted)
				select {
				case <-slowRelease:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			case 1:
				close(fastSeen)
				return testDeliveryError{deliver: func() { close(fastDelivered) }}
			default:
				return errors.New("unexpected partition")
			}
		})
	}()

	t.Cleanup(func() {
		stop()
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
		defer cancel()
		defer broker.Close(closeCtx)
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-closeCtx.Done():
			t.Error("Kafka consumer did not stop")
		}
	})
	defer func() {
		select {
		case <-slowRelease:
		default:
			close(slowRelease)
		}
	}()

	select {
	case <-slowStarted:
	case <-testCtx.Done():
		t.Fatal("slow partition never started")
	}
	require.NoError(t, producer.ProduceSync(testCtx, &kgo.Record{Topic: topic, Partition: 1}).FirstErr())

	fastWait, cancelFast := context.WithTimeout(testCtx, 4*time.Second)
	defer cancelFast()
	select {
	case <-fastSeen:
	case <-fastWait.Done():
		t.Fatal("slow partition blocked fetching the fast partition")
	}
	select {
	case <-slowOffsets:
		t.Fatal("second record from the slow partition ran out of order")
	default:
	}

	close(slowRelease)
	for expectedOffset := int64(1); expectedOffset < slowBatchSize; expectedOffset++ {
		select {
		case offset := <-slowOffsets:
			require.Equal(t, expectedOffset, offset)
		case <-testCtx.Done():
			t.Fatalf("consumer did not resume the slow partition at offset %d", expectedOffset)
		}
	}

	select {
	case <-fastDelivered:
	case <-testCtx.Done():
		t.Fatal("consumer did not retry the failed delivery")
	}
}
