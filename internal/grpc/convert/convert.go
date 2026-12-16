package convert

import (
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	tripv1 "github.com/AL1iX/templateAvitoCourse/internal/generated/trip/v1"
)

func ParseID(field, value string) (string, error) {
	id, err := uuid.Parse(value)
	if err != nil {
		return "", &trip.ValidationError{Field: field, Reason: "must be a valid UUID"}
	}
	return id.String(), nil
}

func ParsePoint(field string, value *tripv1.Coordinates) (trip.Point, error) {
	if value == nil {
		return trip.Point{}, &trip.ValidationError{Field: field, Reason: "is required"}
	}
	if value.Latitude == nil || value.Longitude == nil {
		return trip.Point{}, &trip.ValidationError{Field: field, Reason: "latitude and longitude are required"}
	}
	return trip.Point{Latitude: value.GetLatitude(), Longitude: value.GetLongitude()}, nil
}

func ParseRecordedAt(value *timestamppb.Timestamp) (time.Time, error) {
	if err := value.CheckValid(); err != nil {
		return time.Time{}, &trip.ValidationError{Field: "recorded_at", Reason: "must be a valid timestamp"}
	}
	return value.AsTime(), nil
}

func Trip(value *trip.Trip) *tripv1.Trip {
	if value == nil {
		return nil
	}

	tripStatus := tripv1.TripStatus_TRIP_STATUS_UNSPECIFIED
	switch value.Status() {
	case trip.StatusActive:
		tripStatus = tripv1.TripStatus_TRIP_STATUS_ACTIVE
	case trip.StatusCompleted:
		tripStatus = tripv1.TripStatus_TRIP_STATUS_COMPLETED
	}

	startedAt := value.StartedAt()
	return &tripv1.Trip{
		Id:             value.ID(),
		UserId:         value.UserID(),
		DriverId:       value.DriverID(),
		StartPoint:     toPoint(value.Start()),
		EndPoint:       toPoint(value.End()),
		Price:          value.Price(),
		Status:         tripStatus,
		StartedAt:      toTimestamp(&startedAt),
		FinishedAt:     toTimestamp(value.FinishedAt()),
		LastPositionAt: toTimestamp(value.LastPositionAt()),
	}
}

func Position(value *trip.Position) *tripv1.Position {
	if value == nil {
		return nil
	}
	recordedAt := value.RecordedAt()
	return &tripv1.Position{
		Id:          value.ID(),
		TripId:      value.TripID(),
		Coordinates: toPoint(value.Point()),
		RecordedAt:  toTimestamp(&recordedAt),
	}
}

func toPoint(point trip.Point) *tripv1.Coordinates {
	return &tripv1.Coordinates{Latitude: proto.Float64(point.Latitude), Longitude: proto.Float64(point.Longitude)}
}

func toTimestamp(value *time.Time) *timestamppb.Timestamp {
	if value == nil || value.IsZero() {
		return nil
	}
	return timestamppb.New(*value)
}
