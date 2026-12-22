package tripevents

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	"github.com/AL1iX/templateAvitoCourse/internal/infra/kafka"
)

const completedEventType = "trip.completed"

type completedEvent struct {
	EventID    string    `json:"event_id"`
	EventType  string    `json:"event_type"`
	TripID     string    `json:"trip_id"`
	UserID     string    `json:"user_id"`
	DriverID   string    `json:"driver_id"`
	Price      int64     `json:"price"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	OccurredAt time.Time `json:"occurred_at"`
}

type Finish struct {
	next      finisher
	publisher publisher
	topic     string
	published metric.Int64Counter
	logger    *slog.Logger
}

func New(next finisher, publisher publisher, topic string, meter metric.Meter, logger *slog.Logger) (*Finish, error) {
	published, err := meter.Int64Counter("tripgo.events.published", metric.WithUnit("{event}"))
	if err != nil {
		return nil, fmt.Errorf("register published events counter: %w", err)
	}
	return &Finish{next: next, publisher: publisher, topic: topic, published: published, logger: logger}, nil
}

func (f *Finish) Execute(ctx context.Context, id string) (*trip.Trip, error) {
	t, err := f.next.Execute(ctx, id)
	if err != nil {
		return nil, err
	}

	publishCtx := context.WithoutCancel(ctx)
	result := "ok"
	if err := f.publish(publishCtx, t); err != nil {
		result = "error"
		f.logger.ErrorContext(publishCtx, "publish trip completed event failed", "trip_id", t.ID(), "error", err)
	}
	f.published.Add(publishCtx, 1, metric.WithAttributes(
		attribute.String("event_type", completedEventType), attribute.String("result", result),
	))
	return t, nil
}

func (f *Finish) publish(ctx context.Context, t *trip.Trip) error {
	event := completedEvent{
		EventID:    uuid.NewString(),
		EventType:  completedEventType,
		TripID:     t.ID(),
		UserID:     t.UserID(),
		DriverID:   t.DriverID(),
		Price:      t.Price(),
		StartedAt:  t.StartedAt().UTC(),
		FinishedAt: t.FinishedAt().UTC(),
		OccurredAt: time.Now().UTC(),
	}
	body, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("encode trip completed event: %w", err)
	}
	return f.publisher.Publish(ctx, kafka.Record{
		Topic: f.topic,
		Key:   []byte(event.TripID),
		Value: body,
		Headers: []kafka.Header{
			{Key: "event_type", Value: []byte(event.EventType)},
			{Key: "event_id", Value: []byte(event.EventID)},
			{Key: "content-type", Value: []byte("application/json")},
		},
	})
}
