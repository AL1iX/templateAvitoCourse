package create

import (
	"context"

	"github.com/AL1iX/templateAvitoCourse/internal/model"
)

//go:generate go tool mockgen -source=contract.go -destination=mocks_test.go -package=create

type UseCase interface {
	Execute(ctx context.Context, input model.CreateTripInput) (model.CreateTripResult, error)
}
