package create

import (
	"github.com/google/uuid"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	tripv1 "github.com/AL1iX/templateAvitoCourse/internal/generated/trip/v1"
	"github.com/AL1iX/templateAvitoCourse/internal/grpc/convert"
	"github.com/AL1iX/templateAvitoCourse/internal/model"
)

func toInput(req *tripv1.CreateTripRequest) (model.CreateTripInput, error) {
	if req == nil || req.Price == nil {
		return model.CreateTripInput{}, &trip.ValidationError{Field: "price", Reason: "is required"}
	}
	userID, err := participantID("user_id", req.GetUserId())
	if err != nil {
		return model.CreateTripInput{}, err
	}
	driverID, err := participantID("driver_id", req.GetDriverId())
	if err != nil {
		return model.CreateTripInput{}, err
	}
	start, err := convert.ParsePoint("start_point", req.GetStartPoint())
	if err != nil {
		return model.CreateTripInput{}, err
	}
	end, err := convert.ParsePoint("end_point", req.GetEndPoint())
	if err != nil {
		return model.CreateTripInput{}, err
	}
	return model.CreateTripInput{
		UserID: userID, DriverID: driverID, Start: start, End: end, Price: req.GetPrice(),
	}, nil
}

func participantID(field, value string) (string, error) {
	id, err := convert.ParseID(field, value)
	if err != nil {
		return "", err
	}
	if id == uuid.Nil.String() {
		return "", &trip.ValidationError{Field: field, Reason: "must not be empty"}
	}
	return id, nil
}
