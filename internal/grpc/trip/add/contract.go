package add

import (
	"context"
	"time"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
)

//go:generate go tool mockgen -source=contract.go -destination=mocks_test.go -package=add

type UseCase interface {
	Execute(ctx context.Context, id string, point trip.Point, recordedAt time.Time) (*trip.Position, error)
}

type Canceller interface {
	Cancel(ctx context.Context, id string)
}
