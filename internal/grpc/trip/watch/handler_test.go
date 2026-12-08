package watch

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/AL1iX/templateAvitoCourse/internal/domain/trip"
	tripv1 "github.com/AL1iX/templateAvitoCourse/internal/generated/trip/v1"
	positionwatch "github.com/AL1iX/templateAvitoCourse/internal/usecase/position/watch"
)

const watchTripID = "11111111-1111-4111-8111-111111111111"

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func activeTrip() *trip.Trip {
	return trip.Restore(watchTripID, "user", "driver", trip.Point{}, trip.Point{},
		0, trip.StatusActive, time.Time{}, nil, nil)
}

func TestWatchFanoutAndFinish(t *testing.T) {
	hub := positionwatch.New(2)
	uc := NewMockUseCase(gomock.NewController(t))
	uc.EXPECT().Execute(gomock.Any(), watchTripID).Return(activeTrip(), nil).Times(2)
	client := startWatchServer(t, New(uc, hub, time.Second))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	req := &tripv1.WatchTripPositionsRequest{TripId: watchTripID}
	first, err := client.WatchTripPositions(ctx, req)
	require.NoError(t, err)
	second, err := client.WatchTripPositions(ctx, req)
	require.NoError(t, err)
	_, err = first.Header()
	require.NoError(t, err)
	_, err = second.Header()
	require.NoError(t, err)

	recordedAt := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	hub.Publish(trip.RestorePosition(1, watchTripID, trip.Point{Latitude: 30}, recordedAt))
	for _, stream := range []tripv1.TripService_WatchTripPositionsClient{first, second} {
		position, err := stream.Recv()
		require.NoError(t, err)
		require.EqualValues(t, 1, position.GetId())
		require.Equal(t, watchTripID, position.GetTripId())
		require.Equal(t, recordedAt, position.GetRecordedAt().AsTime())
	}

	hub.Finish(watchTripID)
	_, err = first.Recv()
	require.ErrorIs(t, err, io.EOF)
	_, err = second.Recv()
	require.ErrorIs(t, err, io.EOF)
}

func TestWatchStopsOnShutdownAndClientCancel(t *testing.T) {
	hub := positionwatch.New(2)
	uc := NewMockUseCase(gomock.NewController(t))
	uc.EXPECT().Execute(gomock.Any(), watchTripID).Return(activeTrip(), nil).Times(2)
	client := startWatchServer(t, New(uc, hub, time.Second))
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()

	req := &tripv1.WatchTripPositionsRequest{TripId: watchTripID}
	clientCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cancelled, err := client.WatchTripPositions(clientCtx, req)
	require.NoError(t, err)
	_, err = cancelled.Header()
	require.NoError(t, err)

	shutdown, err := client.WatchTripPositions(ctx, req)
	require.NoError(t, err)
	_, err = shutdown.Header()
	require.NoError(t, err)

	cancel()
	_, err = cancelled.Recv()
	require.Equal(t, codes.Canceled, status.Code(err))

	hub.Close()
	_, err = shutdown.Recv()
	require.ErrorIs(t, err, io.EOF)
}

func TestWatchClosesWhenFinishRacesWithInitialLookup(t *testing.T) {
	hub := positionwatch.New(1)
	uc := NewMockUseCase(gomock.NewController(t))
	uc.EXPECT().Execute(gomock.Any(), watchTripID).
		DoAndReturn(func(context.Context, string) (*trip.Trip, error) {
			hub.Publish(trip.RestorePosition(1, watchTripID, trip.Point{}, time.Time{}))
			hub.Finish(watchTripID)
			return trip.Restore(watchTripID, "user", "driver", trip.Point{}, trip.Point{},
				0, trip.StatusCompleted, time.Time{}, nil, nil), nil
		})
	client := startWatchServer(t, New(uc, hub, time.Second))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	watch, err := client.WatchTripPositions(ctx, &tripv1.WatchTripPositionsRequest{TripId: watchTripID})
	require.NoError(t, err)
	position, err := watch.Recv()
	require.NoError(t, err)
	require.EqualValues(t, 1, position.GetId())
	_, err = watch.Recv()
	require.ErrorIs(t, err, io.EOF)
}

func TestWatchClosesWhenSlowSendIsBlocked(t *testing.T) {
	hub := positionwatch.New(1)
	controller := gomock.NewController(t)
	uc := NewMockUseCase(controller)
	uc.EXPECT().Execute(gomock.Any(), watchTripID).Return(activeTrip(), nil)
	out := NewMockstream(controller)
	deadline, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	ctx, cancel := context.WithCancel(deadline)
	defer cancel()

	ready := make(chan struct{})
	blocked := make(chan struct{})
	released := make(chan struct{})
	out.EXPECT().Context().Return(ctx)
	out.EXPECT().SendHeader(metadata.MD(nil)).DoAndReturn(func(metadata.MD) error {
		close(ready)
		return nil
	})
	out.EXPECT().Send(gomock.Any()).DoAndReturn(func(*tripv1.Position) error {
		close(blocked)
		<-ctx.Done()
		close(released)
		return ctx.Err()
	})

	result := make(chan error, 1)
	go func() {
		result <- New(uc, hub, time.Second).WatchTripPositions(&tripv1.WatchTripPositionsRequest{TripId: watchTripID}, out)
	}()
	waitSignal(t, ctx, ready)
	point := trip.RestorePosition(1, watchTripID, trip.Point{}, time.Time{})
	hub.Publish(point)
	waitSignal(t, ctx, blocked)
	hub.Publish(point)
	hub.Publish(point)
	select {
	case err := <-result:
		require.Equal(t, codes.ResourceExhausted, status.Code(err))
	case <-ctx.Done():
		t.Fatal("handler did not return while Send was blocked")
	}

	cancel()
	waitSignal(t, deadline, released)
}

func TestWatchDrainsQueuedPositionAfterFinish(t *testing.T) {
	hub := positionwatch.New(1)
	controller := gomock.NewController(t)
	uc := NewMockUseCase(controller)
	uc.EXPECT().Execute(gomock.Any(), watchTripID).Return(activeTrip(), nil)
	out := NewMockstream(controller)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	ready := make(chan struct{})
	firstSending := make(chan struct{})
	releaseSend := make(chan struct{})
	out.EXPECT().Context().Return(ctx)
	out.EXPECT().SendHeader(metadata.MD(nil)).DoAndReturn(func(metadata.MD) error {
		close(ready)
		return nil
	})
	gomock.InOrder(
		out.EXPECT().Send(gomock.Cond(func(p *tripv1.Position) bool { return p.GetId() == 1 })).
			DoAndReturn(func(*tripv1.Position) error {
				close(firstSending)
				select {
				case <-releaseSend:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}),
		out.EXPECT().Send(gomock.Cond(func(p *tripv1.Position) bool { return p.GetId() == 2 })).Return(nil),
	)
	result := make(chan error, 1)
	go func() {
		result <- New(uc, hub, time.Second).WatchTripPositions(&tripv1.WatchTripPositionsRequest{TripId: watchTripID}, out)
	}()
	waitSignal(t, ctx, ready)
	hub.Publish(trip.RestorePosition(1, watchTripID, trip.Point{}, time.Time{}))
	waitSignal(t, ctx, firstSending)
	hub.Publish(trip.RestorePosition(2, watchTripID, trip.Point{}, time.Time{}))
	hub.Finish(watchTripID)
	close(releaseSend)
	select {
	case err := <-result:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("handler did not finish after sending queued points")
	}
}

func waitSignal(t *testing.T, ctx context.Context, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-ctx.Done():
		t.Fatal("did not receive expected signal")
	}
}

type watchServer struct {
	tripv1.UnimplementedTripServiceServer
	handler *Handler
}

func (s *watchServer) WatchTripPositions(req *tripv1.WatchTripPositionsRequest, stream grpc.ServerStreamingServer[tripv1.Position]) error {
	return s.handler.WatchTripPositions(req, stream)
}

func startWatchServer(t *testing.T, handler *Handler) tripv1.TripServiceClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	tripv1.RegisterTripServiceServer(server, &watchServer{handler: handler})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
		<-done
	})

	conn, err := grpc.NewClient("passthrough:///watch",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	return tripv1.NewTripServiceClient(conn)
}
