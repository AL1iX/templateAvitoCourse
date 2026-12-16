package list

import (
	"context"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
)

//go:generate go tool mockgen -source=contract.go -destination=mocks_test.go -package=list

type UseCase interface {
	Execute(ctx context.Context, id string) ([]*trip.Position, error)
}
