package list

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	tripv1 "github.com/AL1iX/templateAvitoCourse/internal/generated/trip/v1"
)

const tripID = "11111111-1111-4111-8111-111111111111"

func TestListPositionsPreservesOrder(t *testing.T) {
	ctx := t.Context()
	recordedAt := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	points := []*trip.Position{
		trip.RestorePosition(1, tripID, trip.Point{}, recordedAt),
		trip.RestorePosition(2, tripID, trip.Point{}, recordedAt.Add(time.Second)),
	}
	uc := NewMockUseCase(gomock.NewController(t))
	uc.EXPECT().Execute(ctx, tripID).Return(points, nil)

	got, err := New(uc).ListPositions(ctx, &tripv1.ListPositionsRequest{TripId: tripID})

	require.NoError(t, err)
	require.Len(t, got.GetPositions(), 2)
	require.EqualValues(t, 1, got.GetPositions()[0].GetId())
	require.EqualValues(t, 2, got.GetPositions()[1].GetId())
}

func TestListPositionsRejectsMissingID(t *testing.T) {
	uc := NewMockUseCase(gomock.NewController(t))
	got, err := New(uc).ListPositions(t.Context(), nil)
	require.Nil(t, got)
	require.Equal(t, codes.InvalidArgument, status.Code(err))
}

func TestListPositionsMapsUseCaseErrors(t *testing.T) {
	tests := map[codes.Code]error{
		codes.InvalidArgument:    &trip.ValidationError{Field: "test", Reason: "invalid"},
		codes.NotFound:           trip.ErrTripNotFound,
		codes.FailedPrecondition: trip.ErrTripCompleted,
		codes.AlreadyExists:      trip.ErrDriverBusy,
		codes.Internal:           errors.New("database details"),
	}

	for code, useCaseErr := range tests {
		t.Run(code.String(), func(t *testing.T) {
			ctx := t.Context()
			uc := NewMockUseCase(gomock.NewController(t))
			uc.EXPECT().Execute(ctx, tripID).Return(nil, useCaseErr)

			got, err := New(uc).ListPositions(ctx, &tripv1.ListPositionsRequest{TripId: tripID})

			require.Nil(t, got)
			require.Equal(t, code, status.Code(err))
			require.NotContains(t, status.Convert(err).Message(), "database details")
		})
	}
}
