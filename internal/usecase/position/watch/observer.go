package watch

import (
	"context"
	"time"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
)

//go:generate go tool mockgen -source=observer.go -destination=mocks_test.go -package=watch

type saver interface {
	Execute(ctx context.Context, id string, point trip.Point, recordedAt time.Time) (*trip.Position, error)
}

type finisher interface {
	Execute(ctx context.Context, id string) (*trip.Trip, error)
}

type Save struct {
	next saver
	hub  *Hub
}

func NewSave(next saver, hub *Hub) *Save {
	return &Save{next: next, hub: hub}
}

func (s *Save) Execute(ctx context.Context, id string, point trip.Point, recordedAt time.Time) (*trip.Position, error) {
	unlock, err := s.hub.lockOperation(ctx, id)
	if err != nil {
		return nil, err
	}
	defer unlock()

	position, err := s.next.Execute(ctx, id, point, recordedAt)
	if err != nil {
		return nil, err
	}
	s.hub.Publish(position)
	return position, nil
}

type Finish struct {
	next finisher
	hub  *Hub
}

func NewFinish(next finisher, hub *Hub) *Finish {
	return &Finish{next: next, hub: hub}
}

func (f *Finish) Execute(ctx context.Context, id string) (*trip.Trip, error) {
	unlock, err := f.hub.lockOperation(ctx, id)
	if err != nil {
		return nil, err
	}
	defer unlock()

	finished, err := f.next.Execute(ctx, id)
	if err != nil {
		return nil, err
	}
	f.hub.Finish(id)
	return finished, nil
}
