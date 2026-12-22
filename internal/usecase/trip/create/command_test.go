package create

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	"github.com/AL1iX/templateAvitoCourse/internal/model"
)

func TestCommandHandlerExecutesInsideTransaction(t *testing.T) {
	inboxErr := errors.New("inbox write failed")
	for _, test := range []struct {
		name      string
		duplicate bool
		saveErr   error
		inboxErr  error
	}{
		{name: "new command"},
		{name: "duplicate", duplicate: true},
		{name: "busy driver", saveErr: trip.ErrDriverBusy},
		{name: "inbox write failed", inboxErr: inboxErr},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			repo, inbox, tx, metrics := NewMocktripSaver(ctrl), NewMockcommandStore(ctrl), NewMocktxManager(ctrl), NewMocktripMetrics(ctrl)
			ctx := t.Context()
			txCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			const id = "command-id"
			input := model.CreateTripInput{UserID: "passenger", DriverID: "driver"}
			wantErr := test.saveErr
			if wantErr == nil {
				wantErr = test.inboxErr
			}
			tx.EXPECT().Do(ctx, gomock.Any()).DoAndReturn(func(_ context.Context, run func(context.Context) error) error {
				err := run(txCtx)
				require.ErrorIs(t, err, wantErr)
				return err
			})
			calls := []any{
				inbox.EXPECT().LockCommand(txCtx, id).Return(nil),
				inbox.EXPECT().CommandProcessed(txCtx, id).Return(test.duplicate, nil),
			}
			if !test.duplicate {
				var savedID string
				calls = append(calls, repo.EXPECT().Save(txCtx, gomock.Any()).DoAndReturn(func(_ context.Context, saved *trip.Trip) error {
					savedID = saved.ID()
					require.Equal(t, input.DriverID, saved.DriverID())
					return test.saveErr
				}))
				if test.saveErr == nil {
					calls = append(calls, inbox.EXPECT().SaveProcessedCommand(txCtx, id, gomock.Any()).
						DoAndReturn(func(_ context.Context, _, tripID string) error {
							require.NotEmpty(t, savedID)
							require.Equal(t, savedID, tripID)
							return test.inboxErr
						}))
					if test.inboxErr == nil {
						calls = append(calls, metrics.EXPECT().TripCreated(ctx))
					}
				}
			}
			gomock.InOrder(calls...)

			handler := NewCommandHandler(repo, inbox, tx, metrics, slog.New(slog.NewJSONHandler(io.Discard, nil)))
			duplicate, err := handler.Execute(ctx, id, input)
			require.Equal(t, test.duplicate, duplicate)
			require.ErrorIs(t, err, wantErr)
		})
	}
}
