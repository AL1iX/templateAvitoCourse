package domainerror

import (
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
)

func ToStatus(err error) error {
	var validation *trip.ValidationError

	switch {
	case errors.As(err, &validation):
		return status.Error(codes.InvalidArgument, validation.Error())
	case errors.Is(err, trip.ErrTripNotFound):
		return status.Error(codes.NotFound, "trip not found")
	case errors.Is(err, trip.ErrTripCompleted):
		return status.Error(codes.FailedPrecondition, "trip already completed")
	case errors.Is(err, trip.ErrDriverBusy):
		return status.Error(codes.AlreadyExists, "driver already has an active trip")
	default:
		return internalError{cause: err}
	}
}

type internalError struct {
	cause error
}

func (e internalError) Error() string { return "internal error" }

func (e internalError) Unwrap() error { return e.cause }

func (e internalError) GRPCStatus() *status.Status {
	return status.New(codes.Internal, e.Error())
}
