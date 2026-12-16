package tripcommands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric/noop"
	"go.uber.org/mock/gomock"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	"github.com/AL1iX/templateAvitoCourse/internal/infra/kafka"
	"github.com/AL1iX/templateAvitoCourse/internal/model"
)

const (
	commandID = "3a7c6a5a-76b8-474b-973d-0e91c6aa58dc"
	userID    = "f0ce8c98-ddaa-4953-92c7-37e064d54ee7"
	driverID  = "603819be-d496-4d86-b3c1-5a3f4531ba27"
	topic     = "trip.commands.v1"
	dlqTopic  = "trip.commands.v1.dlq"
	validBody = `{
		"command_id": "` + commandID + `",
		"user_id": "` + userID + `",
		"driver_id": "` + driverID + `",
		"start_point": {"latitude": 0, "longitude": 30},
		"end_point": {"latitude": 59, "longitude": 0},
		"price": 0,
		"issued_at": "2026-12-01T10:00:00Z",
		"future_field": "ignored"
	}`
)

func expectedInput() model.CreateTripInput {
	return model.CreateTripInput{
		UserID: userID, DriverID: driverID,
		Start: trip.Point{Longitude: 30}, End: trip.Point{Latitude: 59},
	}
}

func consumerForTest(t *testing.T, uc creator, broker publisher) *Consumer {
	t.Helper()
	meter := noop.NewMeterProvider().Meter("test")
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	consumer, err := New(uc, broker, dlqTopic, time.Second, meter, logger)
	require.NoError(t, err)
	return consumer
}

func TestHandleValidAndDuplicateCommand(t *testing.T) {
	ctrl := gomock.NewController(t)
	uc := NewMockcreator(ctrl)
	consumer := consumerForTest(t, uc, NewMockpublisher(ctrl))
	ctx := t.Context()
	gomock.InOrder(
		uc.EXPECT().Execute(gomock.Any(), commandID, expectedInput()).Return(false, nil),
		uc.EXPECT().Execute(gomock.Any(), commandID, expectedInput()).Return(true, nil),
	)
	record := kafka.Record{Topic: topic, Key: []byte(driverID), Value: []byte(validBody)}
	require.NoError(t, consumer.Handle(ctx, record))
	require.NoError(t, consumer.Handle(ctx, record))
}

func TestHandleInvalidCommandSendsDLQAndContinues(t *testing.T) {
	ctrl := gomock.NewController(t)
	uc := NewMockcreator(ctrl)
	broker := NewMockpublisher(ctrl)
	consumer := consumerForTest(t, uc, broker)
	ctx := t.Context()
	invalid := kafka.Record{
		Topic: topic, Key: []byte(driverID), Value: []byte(`{"broken"`), Partition: 2, Offset: 9,
		Headers: []kafka.Header{{Key: "content-type", Value: []byte("application/json")}},
	}
	gomock.InOrder(
		broker.EXPECT().Publish(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, dlq kafka.Record) error {
			require.Equal(t, dlqTopic, dlq.Topic)
			require.Equal(t, invalid.Key, dlq.Key)
			require.Equal(t, invalid.Value, dlq.Value)
			headers := make(map[string]string, len(dlq.Headers))
			for _, header := range dlq.Headers {
				headers[header.Key] = string(header.Value)
			}
			require.Equal(t, "application/json", headers["content-type"])
			require.Equal(t, invalidCommand, headers["dlq.reason"])
			require.NotEmpty(t, headers["dlq.error"])
			require.Equal(t, topic, headers["dlq.original_topic"])
			require.Equal(t, "2", headers["dlq.original_partition"])
			require.Equal(t, "9", headers["dlq.original_offset"])
			_, err := time.Parse(time.RFC3339Nano, headers["dlq.occurred_at"])
			require.NoError(t, err)
			return nil
		}),
		uc.EXPECT().Execute(gomock.Any(), commandID, expectedInput()).Return(false, nil),
	)
	require.NoError(t, consumer.Handle(ctx, invalid))
	require.NoError(t, consumer.Handle(ctx, kafka.Record{
		Topic: topic, Key: []byte(driverID), Value: []byte(validBody), Partition: 2, Offset: 10,
	}))
}

func TestHandleClassifiesProcessingFailures(t *testing.T) {
	for _, test := range []struct {
		reason string
		cause  error
	}{
		{reason: "driver_busy", cause: trip.ErrDriverBusy},
		{reason: invalidCommand, cause: &trip.ValidationError{Field: "start_point", Reason: "out of range"}},
		{reason: "processing_failed", cause: errors.New("database unavailable")},
	} {
		t.Run(test.reason, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			uc := NewMockcreator(ctrl)
			broker := NewMockpublisher(ctrl)
			consumer := consumerForTest(t, uc, broker)
			ctx := t.Context()
			uc.EXPECT().Execute(gomock.Any(), commandID, expectedInput()).Return(false, fmt.Errorf("create: %w", test.cause))
			broker.EXPECT().Publish(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, record kafka.Record) error {
				require.Contains(t, record.Headers, kafka.Header{Key: "dlq.reason", Value: []byte(test.reason)})
				return nil
			})

			require.NoError(t, consumer.Handle(ctx, kafka.Record{Topic: topic, Value: []byte(validBody)}))
		})
	}
}

func TestHandleDLQPublishFailureIsUncommittable(t *testing.T) {
	ctrl := gomock.NewController(t)
	uc := NewMockcreator(ctrl)
	broker := NewMockpublisher(ctrl)
	consumer := consumerForTest(t, uc, broker)
	ctx := t.Context()
	writeErr := errors.New("broker unavailable")
	var firstAttempt kafka.Record
	gomock.InOrder(
		uc.EXPECT().Execute(gomock.Any(), commandID, expectedInput()).Return(false, trip.ErrDriverBusy),
		broker.EXPECT().Publish(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, record kafka.Record) error {
			firstAttempt = record
			return writeErr
		}),
		broker.EXPECT().Publish(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, record kafka.Record) error {
			require.Equal(t, firstAttempt, record)
			return nil
		}),
	)
	err := consumer.Handle(ctx, kafka.Record{Topic: topic, Value: []byte(validBody)})
	require.ErrorIs(t, err, writeErr)
	var delivery *deliveryError
	require.ErrorAs(t, err, &delivery)
	require.NoError(t, delivery.RetryDelivery(ctx))
}

func TestHandleProcessingTimeoutStillDeliversToDLQ(t *testing.T) {
	ctrl := gomock.NewController(t)
	uc := NewMockcreator(ctrl)
	broker := NewMockpublisher(ctrl)
	consumer := consumerForTest(t, uc, broker)
	consumer.processingTimeout = time.Nanosecond
	ctx := t.Context()
	gomock.InOrder(
		uc.EXPECT().Execute(gomock.Any(), commandID, expectedInput()).
			DoAndReturn(func(processingCtx context.Context, _ string, _ model.CreateTripInput) (bool, error) {
				<-processingCtx.Done()
				return false, processingCtx.Err()
			}),
		broker.EXPECT().Publish(ctx, gomock.Any()).DoAndReturn(func(deliveryCtx context.Context, record kafka.Record) error {
			require.NoError(t, deliveryCtx.Err())
			require.Contains(t, record.Headers, kafka.Header{Key: "dlq.reason", Value: []byte("processing_failed")})
			require.Contains(t, record.Headers, kafka.Header{Key: "dlq.error", Value: []byte(context.DeadlineExceeded.Error())})
			return nil
		}),
	)
	require.NoError(t, consumer.Handle(ctx, kafka.Record{Topic: topic, Value: []byte(validBody)}))
}

func TestDecodeRejectsMissingFieldsAndTrailingJSON(t *testing.T) {
	for _, value := range []string{
		`null`,
		strings.Replace(validBody, `"longitude": 30`, `"ignored": 30`, 1),
		strings.Replace(validBody, `"price": 0`, `"price": null`, 1),
		strings.Replace(validBody, `"issued_at": "2026-12-01T10:00:00Z"`, `"issued_at": "bad time"`, 1),
		validBody + `{}`,
	} {
		_, _, err := decode([]byte(value))
		require.Error(t, err)
	}
}
