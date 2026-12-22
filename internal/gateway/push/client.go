package push

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pushv1 "github.com/AL1iX/templateAvitoCourse/internal/generated/push/v1"
)

//go:generate go tool mockgen -destination=mocks_test.go -package=push github.com/AL1iX/templateAvitoCourse/internal/generated/push/v1 PushServiceClient

type Client struct {
	conn       *grpc.ClientConn
	service    pushv1.PushServiceClient
	timeout    time.Duration
	propagator propagation.TextMapPropagator
	duration   metric.Float64Histogram
	logger     *slog.Logger
}

type requestError struct {
	cause error
}

func (e requestError) Error() string    { return "send push: " + e.cause.Error() }
func (e requestError) Unwrap() error    { return e.cause }
func (e requestError) GRPCCode() string { return status.Code(e.cause).String() }

func New(addr string, timeout time.Duration, propagator propagation.TextMapPropagator, meter metric.Meter, logger *slog.Logger) (*Client, error) {
	duration, err := meter.Float64Histogram("rpc.client.duration", metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5))
	if err != nil {
		return nil, fmt.Errorf("create rpc client duration metric: %w", err)
	}

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithDisableRetry())
	if err != nil {
		return nil, fmt.Errorf("create push connection: %w", err)
	}
	return &Client{
		conn:       conn,
		service:    pushv1.NewPushServiceClient(conn),
		timeout:    timeout,
		propagator: propagator,
		duration:   duration,
		logger:     logger,
	}, nil
}

func (c *Client) Close() {
	if err := c.conn.Close(); err != nil {
		c.logger.Warn("close push connection", "error", err)
	}
}

func (c *Client) RequestPosition(ctx context.Context, tripID, driverID string) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	headers := propagation.MapCarrier{}
	c.propagator.Inject(ctx, headers)
	md, _ := metadata.FromOutgoingContext(ctx)
	if md == nil {
		md = metadata.MD{}
	}
	for key, value := range headers {
		md.Set(key, value)
	}
	ctx = metadata.NewOutgoingContext(ctx, md)

	start := time.Now()
	_, err := c.service.SendPush(ctx, &pushv1.SendPushRequest{
		RequestId:   uuid.NewString(),
		RecipientId: driverID,
		Kind:        pushv1.PushKind_PUSH_KIND_REQUEST_POSITION,
		Data:        map[string]string{"trip_id": tripID},
	})
	c.duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(
		attribute.String("rpc.method", pushv1.PushService_SendPush_FullMethodName),
		attribute.Int64("rpc.grpc.status_code", int64(status.Code(err))),
	))
	if err != nil {
		return requestError{cause: err}
	}
	return nil
}
