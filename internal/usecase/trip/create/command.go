package create

import (
	"context"
	"fmt"

	"github.com/AL1iX/templateAvitoCourse/internal/model"
)

type commandStore interface {
	LockCommand(ctx context.Context, id string) error
	CommandProcessed(ctx context.Context, id string) (bool, error)
	SaveProcessedCommand(ctx context.Context, id, tripID string) error
}

type CommandHandler struct {
	create *UseCase
	inbox  commandStore
}

func NewCommandHandler(create *UseCase, inbox commandStore) *CommandHandler {
	return &CommandHandler{create: create, inbox: inbox}
}

func (h *CommandHandler) Execute(ctx context.Context, id string, in model.CreateTripInput) (bool, error) {
	var duplicate bool
	var tripID string

	err := h.create.tx.Do(ctx, func(ctx context.Context) error {
		if err := h.inbox.LockCommand(ctx, id); err != nil {
			return err
		}
		var err error
		duplicate, err = h.inbox.CommandProcessed(ctx, id)
		if err != nil || duplicate {
			return err
		}

		t, err := newTrip(in)
		if err != nil {
			return err
		}
		if err := h.create.repo.Save(ctx, t); err != nil {
			return err
		}
		tripID = t.ID()
		return h.inbox.SaveProcessedCommand(ctx, id, tripID)
	})
	if err != nil {
		return false, fmt.Errorf("create trip from command: %w", err)
	}
	if !duplicate {
		h.create.recordCreation(ctx, tripID)
	}
	return duplicate, nil
}
