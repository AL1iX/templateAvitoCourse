package tripevents

import (
	"context"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	"github.com/AL1iX/templateAvitoCourse/internal/infra/kafka"
)

//go:generate go tool mockgen -source=contract.go -destination=mocks_test.go -package=tripevents

type finisher interface {
	Execute(ctx context.Context, id string) (*trip.Trip, error)
}

type publisher interface {
	Publish(ctx context.Context, record kafka.Record) error
}
