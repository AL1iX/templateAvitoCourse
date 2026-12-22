package watch

import (
	"context"
	"io"
	"net"
	"strings"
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

const (
	watchTripID = "11111111-1111-4111-8111-111111111111"
	otherTripID = "22222222-2222-4222-8222-222222222222"
)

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

func TestWatchJoinsBlockedTransportSendWithoutClosingAnotherStream(t *testing.T) {
	hub := positionwatch.New(1)
	uc := NewMockUseCase(gomock.NewController(t))
	uc.EXPECT().Execute(gomock.Any(), watchTripID).Return(activeTrip(), nil)
	uc.EXPECT().Execute(gomock.Any(), otherTripID).Return(activeTrip(), nil)
	server := &flowControlServer{
		handler:     New(uc, hub, time.Second),
		firstSent:   make(chan struct{}),
		sendStarted: make(chan struct{}),
		sendDone:    make(chan struct{}),
		result:      make(chan flowControlResult, 1),
	}
	client := startTestServer(t, server,
		grpc.WithStaticStreamWindowSize(64<<10), grpc.WithStaticConnWindowSize(4<<20))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	slow, err := client.WatchTripPositions(ctx, &tripv1.WatchTripPositionsRequest{TripId: watchTripID})
	require.NoError(t, err)
	_, err = slow.Header()
	require.NoError(t, err)
	other, err := client.WatchTripPositions(ctx, &tripv1.WatchTripPositionsRequest{TripId: otherTripID})
	require.NoError(t, err)
	_, err = other.Header()
	require.NoError(t, err)

	hub.Publish(trip.RestorePosition(1, watchTripID, trip.Point{}, time.Time{}))
	waitSignal(t, ctx, server.firstSent)
	hub.Publish(trip.RestorePosition(2, watchTripID, trip.Point{}, time.Time{}))
	waitSignal(t, ctx, server.sendStarted)
	hub.Publish(trip.RestorePosition(3, watchTripID, trip.Point{}, time.Time{}))
	hub.Publish(trip.RestorePosition(4, watchTripID, trip.Point{}, time.Time{}))

	select {
	case result := <-server.result:
		require.Equal(t, codes.ResourceExhausted, status.Code(result.err))
		require.True(t, result.joined, "Watch returned while the transport Send was still blocked")
	case <-ctx.Done():
		t.Fatal("Watch did not stop while Send was waiting for flow-control credit")
	}

	hub.Publish(trip.RestorePosition(5, otherTripID, trip.Point{}, time.Time{}))
	position, err := other.Recv()
	require.NoError(t, err)
	require.EqualValues(t, 5, position.GetId())
	hub.Finish(otherTripID)
	_, err = other.Recv()
	require.ErrorIs(t, err, io.EOF)
	for {
		_, err := slow.Recv()
		if err != nil {
			require.Equal(t, codes.ResourceExhausted, status.Code(err))
			break
		}
	}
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

type flowControlResult struct {
	err    error
	joined bool
}

type flowControlServer struct {
	tripv1.UnimplementedTripServiceServer
	handler     *Handler
	firstSent   chan struct{}
	sendStarted chan struct{}
	sendDone    chan struct{}
	result      chan flowControlResult
}

func (s *flowControlServer) WatchTripPositions(req *tripv1.WatchTripPositionsRequest, stream grpc.ServerStreamingServer[tripv1.Position]) error {
	if req.GetTripId() != watchTripID {
		return s.handler.WatchTripPositions(req, stream)
	}
	err := s.handler.WatchTripPositions(req, flowControlStream{ServerStreamingServer: stream, server: s})
	result := flowControlResult{err: err}
	select {
	case <-s.sendDone:
		result.joined = true
	default:
	}
	s.result <- result
	return err
}

type flowControlStream struct {
	grpc.ServerStreamingServer[tripv1.Position]
	server *flowControlServer
}

func (s flowControlStream) Send(position *tripv1.Position) error {
	if position.GetId() == 1 {
		defer close(s.server.firstSent)
	}
	if position.GetId() == 2 {
		close(s.server.sendStarted)
		defer close(s.server.sendDone)
	}
	return s.ServerStreamingServer.Send(&tripv1.Position{Id: position.GetId(), TripId: strings.Repeat("x", 256<<10)})
}

func startWatchServer(t *testing.T, handler *Handler) tripv1.TripServiceClient {
	t.Helper()
	return startTestServer(t, &watchServer{handler: handler})
}

func startTestServer(t *testing.T, service tripv1.TripServiceServer, options ...grpc.DialOption) tripv1.TripServiceClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	tripv1.RegisterTripServiceServer(server, service)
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

	options = append(options,
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return listener.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	conn, err := grpc.NewClient("passthrough:///watch", options...)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	return tripv1.NewTripServiceClient(conn)
}
