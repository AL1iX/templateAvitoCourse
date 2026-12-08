package add

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	tripv1 "github.com/AL1iX/templateAvitoCourse/internal/generated/trip/v1"
)

const tripID = "11111111-1111-4111-8111-111111111111"

func request(recordedAt time.Time) *tripv1.AddPositionRequest {
	return &tripv1.AddPositionRequest{
		TripId:      tripID,
		Coordinates: &tripv1.Coordinates{Latitude: proto.Float64(0), Longitude: proto.Float64(0)},
		RecordedAt:  timestamppb.New(recordedAt),
	}
}

func TestAddPositionCancelsOnlyAfterSave(t *testing.T) {
	ctx := t.Context()
	recordedAt := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	saved := trip.RestorePosition(1, tripID, trip.Point{}, recordedAt)
	ctrl := gomock.NewController(t)
	uc := NewMockUseCase(ctrl)
	canceller := NewMockCanceller(ctrl)
	gomock.InOrder(
		uc.EXPECT().Execute(ctx, tripID, trip.Point{}, recordedAt).Return(saved, nil),
		canceller.EXPECT().Cancel(ctx, tripID),
	)

	got, err := New(uc, canceller).AddPosition(ctx, request(recordedAt))

	require.NoError(t, err)
	require.NotNil(t, got)
	require.EqualValues(t, 1, got.GetId())
	require.Equal(t, recordedAt, got.GetRecordedAt().AsTime())
}

func TestAddPositionRejectsInvalidPayload(t *testing.T) {
	ctrl := gomock.NewController(t)
	h := New(NewMockUseCase(ctrl), NewMockCanceller(ctrl))
	missingPoint := &tripv1.AddPositionRequest{TripId: tripID}
	missingLongitude := request(time.Time{})
	missingLongitude.Coordinates.Longitude = nil
	missingTimestamp := request(time.Time{})
	missingTimestamp.RecordedAt = nil
	invalidTimestamp := request(time.Time{})
	invalidTimestamp.RecordedAt = &timestamppb.Timestamp{Nanos: -1}
	for _, req := range []*tripv1.AddPositionRequest{nil, missingPoint, missingLongitude, missingTimestamp, invalidTimestamp} {
		got, err := h.AddPosition(t.Context(), req)

		require.Nil(t, got)
		require.Equal(t, codes.InvalidArgument, status.Code(err))
	}
}

func TestAddPositionMapsUseCaseErrorsWithoutCancellation(t *testing.T) {
	tests := map[codes.Code]error{
		codes.InvalidArgument:    &trip.ValidationError{Field: "test", Reason: "invalid"},
		codes.NotFound:           trip.ErrTripNotFound,
		codes.FailedPrecondition: trip.ErrTripCompleted,
		codes.AlreadyExists:      trip.ErrDriverBusy,
		codes.Internal:           errors.New("database details"),
	}
	recordedAt := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

	for code, useCaseErr := range tests {
		t.Run(code.String(), func(t *testing.T) {
			ctx := t.Context()
			ctrl := gomock.NewController(t)
			uc := NewMockUseCase(ctrl)
			uc.EXPECT().Execute(ctx, tripID, trip.Point{}, recordedAt).Return(nil, useCaseErr)

			got, err := New(uc, NewMockCanceller(ctrl)).AddPosition(ctx, request(recordedAt))

			require.Nil(t, got)
			require.Equal(t, code, status.Code(err))
			require.NotContains(t, status.Convert(err).Message(), "database details")
		})
	}
}
