package tripcommands

import (
	"context"

	"github.com/AL1iX/templateAvitoCourse/internal/infra/kafka"
	"github.com/AL1iX/templateAvitoCourse/internal/model"
)

//go:generate go tool mockgen -source=contract.go -destination=mocks_test.go -package=tripcommands

type creator interface {
	Execute(ctx context.Context, commandID string, input model.CreateTripInput) (bool, error)
}

type publisher interface {
	Publish(ctx context.Context, record kafka.Record) error
}
