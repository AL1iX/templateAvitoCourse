package grpc

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	positionwatch "github.com/AL1iX/templateAvitoCourse/internal/usecase/position/watch"
)

func TestUnaryInterceptorExtractsTraceAndRecoversPanic(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	tp := sdktrace.NewTracerProvider()
	meter := noop.NewMeterProvider().Meter("test")
	middle, err := newInterceptor(logger, tp, propagation.TraceContext{}, meter)
	require.NoError(t, err)

	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	require.NoError(t, err)
	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(
		"traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
	))
	handler := func(ctx context.Context, _ any) (any, error) {
		require.Equal(t, traceID, trace.SpanContextFromContext(ctx).TraceID())
		panic("private failure")
	}

	_, err = middle.unary(ctx, nil, &grpc.UnaryServerInfo{FullMethod: "/tripgo.trip.v1.TripService/GetTrip"}, handler)

	require.Equal(t, codes.Internal, status.Code(err))
	require.NotContains(t, status.Convert(err).Message(), "private failure")
	require.Contains(t, logs.String(), "private failure")
}

func TestNewRegistersTripHealthAndReflection(t *testing.T) {
	meter := noop.NewMeterProvider().Meter("test")
	server, err := New(nil, nil, nil, nil, nil, nil, positionwatch.New(positionwatch.BufferSize), time.Second, slog.Default(),
		sdktrace.NewTracerProvider(), propagation.TraceContext{}, meter)
	require.NoError(t, err)

	services := server.GetServiceInfo()
	require.Contains(t, services, "tripgo.trip.v1.TripService")
	require.Contains(t, services, "grpc.health.v1.Health")
	require.Contains(t, services, "grpc.reflection.v1.ServerReflection")

	for _, service := range []string{"", "tripgo.trip.v1.TripService"} {
		response, err := server.health.Check(t.Context(), &healthv1.HealthCheckRequest{Service: service})
		require.NoError(t, err)
		require.Equal(t, healthv1.HealthCheckResponse_SERVING, response.GetStatus())
	}
	server.ShutdownHealth()
	response, err := server.health.Check(t.Context(), &healthv1.HealthCheckRequest{Service: "tripgo.trip.v1.TripService"})
	require.NoError(t, err)
	require.Equal(t, healthv1.HealthCheckResponse_NOT_SERVING, response.GetStatus())
}
