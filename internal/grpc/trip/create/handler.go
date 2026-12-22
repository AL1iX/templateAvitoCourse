package create

import (
	"context"

	tripv1 "github.com/AL1iX/templateAvitoCourse/internal/generated/trip/v1"
	"github.com/AL1iX/templateAvitoCourse/internal/grpc/convert"
	"github.com/AL1iX/templateAvitoCourse/internal/grpc/domainerror"
)

type Handler struct {
	uc UseCase
}

func New(uc UseCase) *Handler {
	return &Handler{uc: uc}
}

func (h *Handler) CreateTrip(ctx context.Context, req *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	input, err := toInput(req)
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}
	created, err := h.uc.Execute(ctx, input)
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}
	return convert.Trip(created.Trip), nil
}
