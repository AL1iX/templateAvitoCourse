package watch

import (
	"context"

	"google.golang.org/grpc/metadata"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	tripv1 "github.com/AL1iX/templateAvitoCourse/internal/generated/trip/v1"
)

//go:generate go tool mockgen -source=contract.go -destination=mocks_test.go -package=watch

type UseCase interface {
	Execute(ctx context.Context, id string) (*trip.Trip, error)
}

type stream interface {
	Context() context.Context
	Send(*tripv1.Position) error
	SendHeader(metadata.MD) error
}
