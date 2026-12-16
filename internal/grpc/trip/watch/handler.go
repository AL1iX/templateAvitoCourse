package watch

import (
	"context"
	"fmt"
	"runtime/debug"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	tripv1 "github.com/AL1iX/templateAvitoCourse/internal/generated/trip/v1"
	"github.com/AL1iX/templateAvitoCourse/internal/grpc/convert"
	"github.com/AL1iX/templateAvitoCourse/internal/grpc/domainerror"
	positionwatch "github.com/AL1iX/templateAvitoCourse/internal/usecase/position/watch"
)

type Handler struct {
	uc           UseCase
	hub          *positionwatch.Hub
	drainTimeout time.Duration
}

func New(uc UseCase, hub *positionwatch.Hub, drainTimeout time.Duration) *Handler {
	return &Handler{uc: uc, hub: hub, drainTimeout: drainTimeout}
}

func (h *Handler) WatchTripPositions(req *tripv1.WatchTripPositionsRequest, out stream) (resultErr error) {
	id, err := convert.ParseID("trip_id", req.GetTripId())
	if err != nil {
		return domainerror.ToStatus(err)
	}
	subscription, err := h.hub.Subscribe(id)
	if err != nil {
		return status.Error(codes.Unavailable, "position subscriptions are closed")
	}
	defer subscription.Close()

	ctx := out.Context()
	found, err := h.uc.Execute(ctx, id)
	if err != nil {
		return domainerror.ToStatus(err)
	}
	if found.Status() == trip.StatusCompleted {
		h.hub.Finish(id)
	}
	if err := out.SendHeader(nil); err != nil {
		return err
	}

	sendCtx, stopSend := context.WithCancel(ctx)
	sent := make(chan error, 1)
	senderDone := make(chan struct{})
	go func() {
		defer close(senderDone)
		sendPositions(sendCtx, out, subscription, sent)
	}()
	defer func() {
		stopSend()
		waitForSender(ctx, senderDone, resultErr)
	}()

	select {
	case <-subscription.Finishing():
		return h.drain(ctx, subscription, sent)
	case <-subscription.Done():
		return subscriptionStatus(subscription)
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	case err := <-sent:
		select {
		case <-subscription.Done():
			return subscriptionStatus(subscription)
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		default:
			return err
		}
	}
}

func waitForSender(ctx context.Context, done <-chan struct{}, resultErr error) {
	select {
	case <-done:
		return
	default:
	}

	if ctx.Err() == nil {
		// In grpc-go, writing the terminal status cancels the HTTP/2 stream's write quota wait.
		transport, ok := grpc.ServerTransportStreamFromContext(ctx).(interface {
			WriteStatus(*status.Status) error
		})
		if ok {
			_ = transport.WriteStatus(status.Convert(resultErr))
		}
	}
	if ctx.Err() != nil {
		<-done
	}
}

func (h *Handler) drain(ctx context.Context, subscription *positionwatch.Subscription, sent <-chan error) error {
	timer := time.NewTimer(h.drainTimeout)
	defer timer.Stop()
	select {
	case err := <-sent:
		return err
	case <-subscription.Done():
		return subscriptionStatus(subscription)
	case <-ctx.Done():
		return status.FromContextError(ctx.Err()).Err()
	case <-timer.C:
		return status.Error(codes.ResourceExhausted, "position subscriber did not drain before timeout")
	}
}

func subscriptionStatus(sub *positionwatch.Subscription) error {
	if sub.Err() != nil {
		return status.Error(codes.ResourceExhausted, "position subscriber is too slow")
	}
	return nil
}

func sendPositions(
	ctx context.Context,
	out stream,
	sub *positionwatch.Subscription,
	result chan<- error,
) {
	var err error
	defer func() {
		if value := recover(); value != nil {
			err = domainerror.ToStatus(fmt.Errorf("panic sending position: %v\n%s", value, debug.Stack()))
		}
		result <- err
	}()

	for {
		select {
		case <-sub.Done():
			return
		case <-ctx.Done():
			return
		case position, ok := <-sub.Updates():
			if !ok {
				return
			}
			if err = out.Send(convert.Position(position)); err != nil {
				return
			}
		}
	}
}
