package tripevents

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric/noop"
	"go.uber.org/mock/gomock"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	"github.com/AL1iX/templateAvitoCourse/internal/infra/kafka"
)

func TestFinishPublishesCompletedEventAfterRequestCancellation(t *testing.T) {
	type traceKey struct{}
	ctx, cancel := context.WithDeadline(context.WithValue(t.Context(), traceKey{}, "request trace"), time.Now().Add(time.Minute))
	defer cancel()
	startedAt := time.Date(2026, 12, 8, 8, 30, 0, 0, time.FixedZone("local", 5*60*60))
	finishedAt := startedAt.Add(15 * time.Minute)
	const id = "11111111-1111-4111-8111-111111111111"
	finished := trip.Restore(id, "user", "driver", trip.Point{}, trip.Point{},
		500, trip.StatusCompleted, startedAt, &finishedAt, nil)

	controller := gomock.NewController(t)
	next := NewMockfinisher(controller)
	broker := NewMockpublisher(controller)
	gomock.InOrder(
		next.EXPECT().Execute(ctx, id).DoAndReturn(func(context.Context, string) (*trip.Trip, error) {
			cancel()
			return finished, nil
		}),
		broker.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(publishCtx context.Context, record kafka.Record) error {
			require.ErrorIs(t, ctx.Err(), context.Canceled)
			require.NoError(t, publishCtx.Err())
			_, hasDeadline := publishCtx.Deadline()
			require.False(t, hasDeadline)
			require.Equal(t, "request trace", publishCtx.Value(traceKey{}))
			var body completedEvent
			require.NoError(t, json.Unmarshal(record.Value, &body))
			require.Equal(t, "trip.events.v1", record.Topic)
			require.Equal(t, id, string(record.Key))
			require.Equal(t, id, body.TripID)
			require.Equal(t, "user", body.UserID)
			require.Equal(t, "driver", body.DriverID)
			require.EqualValues(t, 500, body.Price)
			require.Equal(t, "trip.completed", body.EventType)
			require.NoError(t, uuid.Validate(body.EventID))
			require.Equal(t, startedAt.UTC(), body.StartedAt)
			require.Equal(t, finishedAt.UTC(), body.FinishedAt)
			require.False(t, body.OccurredAt.IsZero())
			require.ElementsMatch(t, []kafka.Header{
				{Key: "event_type", Value: []byte("trip.completed")},
				{Key: "event_id", Value: []byte(body.EventID)},
				{Key: "content-type", Value: []byte("application/json")},
			}, record.Headers)
			return errors.New("broker unavailable")
		}),
	)

	handler, err := New(next, broker, "trip.events.v1", noop.NewMeterProvider().Meter("test"),
		slog.New(slog.NewJSONHandler(io.Discard, nil)))
	require.NoError(t, err)
	got, err := handler.Execute(ctx, id)
	require.NoError(t, err)
	require.Same(t, finished, got)
}

func TestFinishDoesNotPublishOnUseCaseError(t *testing.T) {
	ctx := t.Context()
	controller := gomock.NewController(t)
	next := NewMockfinisher(controller)
	broker := NewMockpublisher(controller)
	next.EXPECT().Execute(ctx, "trip").Return(nil, trip.ErrTripCompleted)

	handler, err := New(next, broker, "trip.events.v1", noop.NewMeterProvider().Meter("test"),
		slog.New(slog.NewJSONHandler(io.Discard, nil)))
	require.NoError(t, err)
	_, err = handler.Execute(ctx, "trip")
	require.ErrorIs(t, err, trip.ErrTripCompleted)
}
