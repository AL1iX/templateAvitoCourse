package create

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	tripv1 "github.com/AL1iX/templateAvitoCourse/internal/generated/trip/v1"
	"github.com/AL1iX/templateAvitoCourse/internal/model"
)

const (
	tripID   = "11111111-1111-4111-8111-111111111111"
	userID   = "22222222-2222-4222-8222-222222222222"
	driverID = "33333333-3333-4333-8333-333333333333"
)

func validRequest() *tripv1.CreateTripRequest {
	return &tripv1.CreateTripRequest{
		UserId:     userID,
		DriverId:   driverID,
		StartPoint: &tripv1.Coordinates{Latitude: proto.Float64(0), Longitude: proto.Float64(0)},
		EndPoint:   &tripv1.Coordinates{Latitude: proto.Float64(0), Longitude: proto.Float64(0)},
		Price:      proto.Int64(0),
	}
}

func TestCreateTripAcceptsExplicitZeroPrice(t *testing.T) {
	ctx := t.Context()
	uc := NewMockUseCase(gomock.NewController(t))
	created := trip.Restore(tripID, userID, driverID, trip.Point{}, trip.Point{},
		0, trip.StatusActive, time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC), nil, nil)
	uc.EXPECT().Execute(ctx, model.CreateTripInput{UserID: userID, DriverID: driverID}).
		Return(model.CreateTripResult{Trip: created}, nil)

	got, err := New(uc).CreateTrip(ctx, validRequest())

	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, tripID, got.GetId())
	require.Zero(t, got.GetPrice())
}

func TestCreateTripRejectsMissingFieldsAndNilUUID(t *testing.T) {
	h := New(NewMockUseCase(gomock.NewController(t)))
	missingPrice := validRequest()
	missingPrice.Price = nil
	missingPoint := validRequest()
	missingPoint.StartPoint = nil
	missingLatitude := validRequest()
	missingLatitude.StartPoint.Latitude = nil
	nilUUID := validRequest()
	nilUUID.DriverId = "00000000-0000-0000-0000-000000000000"

	for _, request := range []*tripv1.CreateTripRequest{nil, missingPrice, missingPoint, missingLatitude, nilUUID} {
		got, err := h.CreateTrip(t.Context(), request)
		require.Nil(t, got)
		require.Equal(t, codes.InvalidArgument, status.Code(err))
	}
}

func TestCreateTripMapsUseCaseErrors(t *testing.T) {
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
			uc.EXPECT().Execute(ctx, model.CreateTripInput{UserID: userID, DriverID: driverID}).
				Return(model.CreateTripResult{}, useCaseErr)

			got, err := New(uc).CreateTrip(ctx, validRequest())

			require.Nil(t, got)
			require.Equal(t, code, status.Code(err))
			require.NotContains(t, status.Convert(err).Message(), "database details")
		})
	}
}
