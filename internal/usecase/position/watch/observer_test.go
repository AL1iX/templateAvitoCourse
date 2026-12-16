package watch

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
)

func TestFinishWaitsForCommittedPositionToBePublished(t *testing.T) {
	const id = "trip"
	hub := New(1)
	sub, err := hub.Subscribe(id)
	require.NoError(t, err)
	defer sub.Close()

	controller := gomock.NewController(t)
	saver := NewMocksaver(controller)
	finisher := NewMockfinisher(controller)
	point := trip.Point{}
	now := time.Now()
	position := trip.RestorePosition(1, id, point, now)
	completed := trip.Restore(id, "user", "driver", point, point, 0, trip.StatusCompleted, now, &now, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	saveEntered := make(chan struct{})
	releaseSave := make(chan struct{})
	saver.EXPECT().Execute(ctx, id, point, now).DoAndReturn(
		func(context.Context, string, trip.Point, time.Time) (*trip.Position, error) {
			close(saveEntered)
			select {
			case <-releaseSave:
				return position, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	)
	published := make(chan *trip.Position, 1)
	finisher.EXPECT().Execute(ctx, id).DoAndReturn(func(context.Context, string) (*trip.Trip, error) {
		select {
		case update := <-sub.Updates():
			published <- update
		default:
			published <- nil
		}
		return completed, nil
	})

	saveDone := make(chan error, 1)
	go func() {
		_, err := NewSave(saver, hub).Execute(ctx, id, point, now)
		saveDone <- err
	}()
	select {
	case <-saveEntered:
	case <-ctx.Done():
		t.Fatal("save use case did not start")
	}

	finishDone := make(chan error, 1)
	go func() {
		_, err := NewFinish(finisher, hub).Execute(ctx, id)
		finishDone <- err
	}()
	require.Eventually(t, func() bool {
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return hub.operations[id].users == 2
	}, time.Second, time.Millisecond)
	close(releaseSave)

	select {
	case err := <-saveDone:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("save did not publish the position")
	}
	select {
	case err := <-finishDone:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("finish did not close the subscription")
	}
	require.Same(t, position, <-published)
	require.Empty(t, hub.operations)
}
