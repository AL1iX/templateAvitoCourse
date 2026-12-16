package create

import (
	"context"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	"github.com/AL1iX/templateAvitoCourse/internal/model"
)

//go:generate go tool mockgen -source=contract.go -destination=mocks_test.go -package=create

type tripSaver interface {
	Save(ctx context.Context, t *trip.Trip) error
}

type tripRepository interface {
	tripSaver
	GetByID(ctx context.Context, id string) (*trip.Trip, error)
}

type commandStore interface {
	LockCommand(ctx context.Context, id string) error
	CommandProcessed(ctx context.Context, id string) (bool, error)
	SaveProcessedCommand(ctx context.Context, id, tripID string) error
}

type idempotencyStore interface {
	Find(ctx context.Context, key string) (model.IdempotencyRecord, bool, error)
	Reserve(ctx context.Context, key, requestHash string) (bool, error)
	Complete(ctx context.Context, key, tripID string) error
}

type txManager interface {
	Do(ctx context.Context, fn func(ctx context.Context) error) error
}

type tripMetrics interface {
	TripCreated(ctx context.Context)
}
