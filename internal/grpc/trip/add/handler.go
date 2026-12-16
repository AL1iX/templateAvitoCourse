package add

import (
	"context"

	tripv1 "github.com/AL1iX/templateAvitoCourse/internal/generated/trip/v1"
	"github.com/AL1iX/templateAvitoCourse/internal/grpc/convert"
	"github.com/AL1iX/templateAvitoCourse/internal/grpc/domainerror"
)

type Handler struct {
	uc        UseCase
	canceller Canceller
}

func New(uc UseCase, canceller Canceller) *Handler {
	return &Handler{uc: uc, canceller: canceller}
}

func (h *Handler) AddPosition(ctx context.Context, req *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	id, err := convert.ParseID("trip_id", req.GetTripId())
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}
	point, err := convert.ParsePoint("coordinates", req.GetCoordinates())
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}
	recordedAt, err := convert.ParseRecordedAt(req.GetRecordedAt())
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}
	saved, err := h.uc.Execute(ctx, id, point, recordedAt)
	if err != nil {
		return nil, domainerror.ToStatus(err)
	}
	h.canceller.Cancel(ctx, id)
	return convert.Position(saved), nil
}
