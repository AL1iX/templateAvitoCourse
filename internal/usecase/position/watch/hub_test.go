package watch

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
)

func TestHubPublishesToEachSubscriberAndDropsOnlySlowSubscriber(t *testing.T) {
	hub := New(1)
	fast, err := hub.Subscribe("watched")
	require.NoError(t, err)
	slow, err := hub.Subscribe("watched")
	require.NoError(t, err)
	unrelated, err := hub.Subscribe("unrelated")
	require.NoError(t, err)

	first := trip.RestorePosition(1, "watched", trip.Point{}, time.Time{})
	second := trip.RestorePosition(2, "watched", trip.Point{}, time.Time{})
	hub.Publish(first)
	require.Same(t, first, nextPosition(t, fast))
	hub.Publish(second)
	require.Same(t, second, nextPosition(t, fast))
	require.Same(t, first, nextPosition(t, slow))
	require.ErrorIs(t, slow.Err(), ErrSlowConsumer)

	select {
	case <-unrelated.Updates():
		t.Fatal("received an update for a different trip")
	default:
	}
	assertOpen(t, fast)
	assertOpen(t, unrelated)
}

func TestHubFinishesOnlyTripAndClosesAllOnShutdown(t *testing.T) {
	hub := New(1)
	finished, err := hub.Subscribe("finished")
	require.NoError(t, err)
	stopped, err := hub.Subscribe("other")
	require.NoError(t, err)

	hub.Finish("finished")
	select {
	case <-finished.Finishing():
	default:
		t.Fatal("subscription did not begin draining")
	}
	_, open := <-finished.Updates()
	require.False(t, open)
	assertOpen(t, finished)
	assertOpen(t, stopped)

	hub.Close()
	hub.Close()
	finished.Close()
	stopped.Close()
	assertClosed(t, stopped)
	assertClosed(t, finished)
	_, err = hub.Subscribe("new")
	require.ErrorIs(t, err, ErrClosed)
}

func TestSubscriptionCloseUnregisters(t *testing.T) {
	hub := New(1)
	subscription, err := hub.Subscribe("trip")
	require.NoError(t, err)

	subscription.Close()
	subscription.Close()
	require.Empty(t, hub.subscribers)
	assertClosed(t, subscription)
}

func nextPosition(t *testing.T, sub *Subscription) *trip.Position {
	t.Helper()
	select {
	case position := <-sub.Updates():
		return position
	default:
		t.Fatal("expected a pending position")
		return nil
	}
}

func assertOpen(t *testing.T, sub *Subscription) {
	t.Helper()
	select {
	case <-sub.Done():
		t.Fatal("subscription closed unexpectedly")
	default:
	}
}

func assertClosed(t *testing.T, sub *Subscription) {
	t.Helper()
	select {
	case <-sub.Done():
		require.NoError(t, sub.Err())
	default:
		t.Fatal("subscription remained open")
	}
}
