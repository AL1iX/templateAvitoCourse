package create

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/AL1iX/templateAvitoCourse/internal/model"
)

type CommandHandler struct {
	repo    tripSaver
	inbox   commandStore
	tx      txManager
	metrics tripMetrics
	logger  *slog.Logger
}

func NewCommandHandler(repo tripSaver, inbox commandStore, tx txManager, metrics tripMetrics, logger *slog.Logger) *CommandHandler {
	return &CommandHandler{repo: repo, inbox: inbox, tx: tx, metrics: metrics, logger: logger}
}

func (h *CommandHandler) Execute(ctx context.Context, id string, in model.CreateTripInput) (bool, error) {
	var duplicate bool
	var tripID string

	err := h.tx.Do(ctx, func(ctx context.Context) error {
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
		if err := h.repo.Save(ctx, t); err != nil {
			return err
		}
		tripID = t.ID()
		return h.inbox.SaveProcessedCommand(ctx, id, tripID)
	})
	if err != nil {
		return false, fmt.Errorf("create trip from command: %w", err)
	}
	if !duplicate {
		recordCreation(ctx, h.metrics, h.logger, tripID)
	}
	return duplicate, nil
}
