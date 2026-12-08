package finish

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

func (h *Handler) FinishTrip(ctx context.Context, req *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	id, err := convert.ParseID("trip_id", req.GetTripId())
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}
	finished, err := h.uc.Execute(ctx, id)
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}
	return convert.Trip(finished), nil
}
