package finish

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

func TestFinishTrip(t *testing.T) {
	ctx := t.Context()
	startedAt := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	lastPositionAt := startedAt.Add(time.Minute)
	found := trip.Restore(
		tripID,
		"22222222-2222-4222-8222-222222222222",
		"33333333-3333-4333-8333-333333333333",
		trip.Point{Latitude: 56.8, Longitude: 60.6},
		trip.Point{Latitude: 56.9, Longitude: 60.7},
		500, trip.StatusCompleted, startedAt, &startedAt, &lastPositionAt,
	)

	uc := NewMockUseCase(gomock.NewController(t))
	uc.EXPECT().Execute(ctx, tripID).Return(found, nil)

	got, err := New(uc).FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: tripID})

	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, tripID, got.GetId())
	require.Equal(t, tripv1.TripStatus_TRIP_STATUS_COMPLETED, got.GetStatus())
	require.Equal(t, startedAt, got.GetStartedAt().AsTime())
	require.Equal(t, lastPositionAt, got.GetLastPositionAt().AsTime())
	require.Equal(t, startedAt, got.GetFinishedAt().AsTime())
}

func TestFinishTripRejectsInvalidID(t *testing.T) {
	handler := New(NewMockUseCase(gomock.NewController(t)))
	for _, req := range []*tripv1.FinishTripRequest{nil, {}, {TripId: "bad-id"}} {
		got, err := handler.FinishTrip(t.Context(), req)
		require.Nil(t, got)
		require.Equal(t, codes.InvalidArgument, status.Code(err))
	}
}

func TestFinishTripMapsUseCaseErrors(t *testing.T) {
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

			got, err := New(uc).FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: tripID})

			require.Nil(t, got)
			require.Equal(t, code, status.Code(err))
			require.NotContains(t, status.Convert(err).Message(), "database details")
		})
	}
}
