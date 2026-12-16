package grpc

import (
	"context"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	tripv1 "github.com/AL1iX/templateAvitoCourse/internal/generated/trip/v1"
	"github.com/AL1iX/templateAvitoCourse/internal/grpc/trip/add"
	"github.com/AL1iX/templateAvitoCourse/internal/grpc/trip/create"
	"github.com/AL1iX/templateAvitoCourse/internal/grpc/trip/finish"
	"github.com/AL1iX/templateAvitoCourse/internal/grpc/trip/get"
	"github.com/AL1iX/templateAvitoCourse/internal/grpc/trip/list"
	watchgrpc "github.com/AL1iX/templateAvitoCourse/internal/grpc/trip/watch"
	positionwatch "github.com/AL1iX/templateAvitoCourse/internal/usecase/position/watch"
)

type tripService struct {
	tripv1.UnimplementedTripServiceServer
	create *create.Handler
	get    *get.Handler
	finish *finish.Handler
	add    *add.Handler
	list   *list.Handler
	watch  *watchgrpc.Handler
}

type Server struct {
	*grpc.Server
	health *health.Server
}

func (s *Server) ShutdownHealth() {
	s.health.Shutdown()
}

func New(
	createUC create.UseCase,
	getUC get.UseCase,
	finishUC finish.UseCase,
	addUC add.UseCase,
	listUC list.UseCase,
	canceller add.Canceller,
	positionHub *positionwatch.Hub,
	watchDrainTimeout time.Duration,
	logger *slog.Logger,
	tracerProvider trace.TracerProvider,
	propagator propagation.TextMapPropagator,
	meter metric.Meter,
) (*Server, error) {
	interceptor, err := newInterceptor(logger, tracerProvider, propagator, meter)
	if err != nil {
		return nil, err
	}
	server := grpc.NewServer(
		grpc.UnaryInterceptor(interceptor.unary),
		grpc.StreamInterceptor(interceptor.stream),
	)

	tripv1.RegisterTripServiceServer(server, &tripService{
		create: create.New(createUC),
		get:    get.New(getUC),
		finish: finish.New(finishUC),
		add:    add.New(addUC, canceller),
		list:   list.New(listUC),
		watch:  watchgrpc.New(getUC, positionHub, watchDrainTimeout),
	})
	healthService := health.NewServer()
	healthService.SetServingStatus(tripv1.TripService_ServiceDesc.ServiceName, healthv1.HealthCheckResponse_SERVING)
	healthv1.RegisterHealthServer(server, healthService)
	reflection.Register(server)
	return &Server{Server: server, health: healthService}, nil
}

func (s *tripService) CreateTrip(ctx context.Context, req *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	return s.create.CreateTrip(ctx, req)
}

func (s *tripService) GetTrip(ctx context.Context, req *tripv1.GetTripRequest) (*tripv1.Trip, error) {
	return s.get.GetTrip(ctx, req)
}

func (s *tripService) FinishTrip(ctx context.Context, req *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	return s.finish.FinishTrip(ctx, req)
}

func (s *tripService) AddPosition(ctx context.Context, req *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	return s.add.AddPosition(ctx, req)
}

func (s *tripService) ListPositions(ctx context.Context, req *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	return s.list.ListPositions(ctx, req)
}

func (s *tripService) WatchTripPositions(req *tripv1.WatchTripPositionsRequest, stream grpc.ServerStreamingServer[tripv1.Position]) error {
	return s.watch.WatchTripPositions(req, stream)
}
