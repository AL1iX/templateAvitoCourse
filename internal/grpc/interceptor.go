package grpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/AL1iX/templateAvitoCourse/internal/grpc/domainerror"
)

const instrumentationName = "github.com/AL1iX/templateAvitoCourse/internal/grpc"

type interceptor struct {
	logger     *slog.Logger
	tracer     trace.Tracer
	propagator propagation.TextMapPropagator
	duration   metric.Float64Histogram
}

func newInterceptor(
	logger *slog.Logger,
	tp trace.TracerProvider,
	propagator propagation.TextMapPropagator,
	meter metric.Meter,
) (*interceptor, error) {
	duration, err := meter.Float64Histogram("rpc.server.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create grpc server duration histogram: %w", err)
	}
	return &interceptor{
		logger: logger, tracer: tp.Tracer(instrumentationName), propagator: propagator, duration: duration,
	}, nil
}

func (i *interceptor) unary(
	ctx context.Context,
	req any,
	info *grpc.UnaryServerInfo,
	next grpc.UnaryHandler,
) (response any, err error) {
	ctx, finish := i.begin(ctx, info.FullMethod)
	defer func() { finish(err) }()
	defer recoverRPC(&err)
	return next(ctx, req)
}

func (i *interceptor) stream(
	server any,
	stream grpc.ServerStream,
	info *grpc.StreamServerInfo,
	next grpc.StreamHandler,
) (err error) {
	ctx, finish := i.begin(stream.Context(), info.FullMethod)
	defer func() { finish(err) }()
	defer recoverRPC(&err)
	return next(server, serverStream{ServerStream: stream, ctx: ctx})
}

func (i *interceptor) begin(ctx context.Context, method string) (context.Context, func(error)) {
	md, _ := metadata.FromIncomingContext(ctx)
	ctx = i.propagator.Extract(ctx, metadataCarrier(md))
	methodAttr := attribute.String("rpc.method", method)
	ctx, span := i.tracer.Start(ctx, method, trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(methodAttr),
	)
	startedAt := time.Now()

	return ctx, func(err error) {
		defer span.End()
		duration := time.Since(startedAt)
		code := status.Code(err)
		codeAttr := attribute.Int("rpc.grpc.status_code", int(code))
		span.SetAttributes(codeAttr)
		i.duration.Record(ctx, duration.Seconds(), metric.WithAttributes(methodAttr, codeAttr))

		if code == codes.Internal {
			span.SetStatus(otelcodes.Error, code.String())
			cause := errors.Unwrap(err)
			if cause == nil {
				cause = err
			}
			i.logger.ErrorContext(ctx, "grpc request failed",
				"method", method, "status", code.String(), "duration_ms", duration.Milliseconds(), "error", cause,
			)
			return
		}

		i.logger.InfoContext(ctx, "grpc request handled",
			"method", method, "status", code.String(), "duration_ms", duration.Milliseconds(),
		)
	}
}

func recoverRPC(err *error) {
	if value := recover(); value != nil {
		*err = domainerror.ToStatus(fmt.Errorf("panic: %v\n%s", value, debug.Stack()))
	}
}

type serverStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s serverStream) Context() context.Context { return s.ctx }

type metadataCarrier metadata.MD

func (m metadataCarrier) Get(key string) string {
	values := metadata.MD(m).Get(key)
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func (m metadataCarrier) Set(key, value string) { metadata.MD(m).Set(key, value) }

func (m metadataCarrier) Keys() []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	return keys
}
