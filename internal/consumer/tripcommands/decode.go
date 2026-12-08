package tripcommands

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	"github.com/AL1iX/templateAvitoCourse/internal/model"
)

type command struct {
	CommandID  uuid.UUID  `json:"command_id"`
	UserID     uuid.UUID  `json:"user_id"`
	DriverID   uuid.UUID  `json:"driver_id"`
	StartPoint *point     `json:"start_point"`
	EndPoint   *point     `json:"end_point"`
	Price      *int64     `json:"price"`
	IssuedAt   *time.Time `json:"issued_at"`
}

type point struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}

func decode(value []byte) (string, model.CreateTripInput, error) {
	var payload command
	if err := json.Unmarshal(value, &payload); err != nil {
		return "", model.CreateTripInput{}, fmt.Errorf("decode create trip command: %w", err)
	}
	if err := payload.validate(); err != nil {
		return "", model.CreateTripInput{}, err
	}
	return payload.CommandID.String(), model.CreateTripInput{
		UserID:   payload.UserID.String(),
		DriverID: payload.DriverID.String(),
		Start:    trip.Point{Latitude: *payload.StartPoint.Latitude, Longitude: *payload.StartPoint.Longitude},
		End:      trip.Point{Latitude: *payload.EndPoint.Latitude, Longitude: *payload.EndPoint.Longitude},
		Price:    *payload.Price,
	}, nil
}

func (c command) validate() error {
	var field string
	switch {
	case c.CommandID == uuid.Nil:
		field = "command_id"
	case c.UserID == uuid.Nil:
		field = "user_id"
	case c.DriverID == uuid.Nil:
		field = "driver_id"
	case !c.StartPoint.complete():
		field = "start_point"
	case !c.EndPoint.complete():
		field = "end_point"
	case c.Price == nil:
		field = "price"
	case c.IssuedAt == nil || c.IssuedAt.IsZero():
		field = "issued_at"
	default:
		return nil
	}
	return &trip.ValidationError{Field: field, Reason: "must be set"}
}

func (p *point) complete() bool {
	return p != nil && p.Latitude != nil && p.Longitude != nil
}
