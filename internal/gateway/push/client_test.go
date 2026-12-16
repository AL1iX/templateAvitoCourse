package push

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pushv1 "github.com/AL1iX/templateAvitoCourse/internal/generated/push/v1"
)

const (
	tripID   = "11111111-1111-4111-8111-111111111111"
	driverID = "33333333-3333-4333-8333-333333333333"
)

func testClient(t *testing.T, meter metric.Meter) (*Client, *MockPushServiceClient) {
	t.Helper()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	client, err := New("dns:///push.invalid:9090", time.Minute, propagation.TraceContext{}, meter, logger)
	require.NoError(t, err)
	t.Cleanup(client.Close)

	service := NewMockPushServiceClient(gomock.NewController(t))
	client.service = service
	return client, service
}

func TestRequestPositionSendsRPCWithContext(t *testing.T) {
	client, service := testClient(t, noop.NewMeterProvider().Meter("test"))
	ctx, span := sdktrace.NewTracerProvider().Tracer("test").Start(t.Context(), "push")
	defer span.End()
	ctx = metadata.AppendToOutgoingContext(ctx, "test-header", "keep", "traceparent", "stale")

	service.EXPECT().SendPush(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context,
		req *pushv1.SendPushRequest, _ ...grpc.CallOption,
	) (*pushv1.SendPushResponse, error) {
		_, err := uuid.Parse(req.GetRequestId())
		require.NoError(t, err)
		require.Equal(t, driverID, req.GetRecipientId())
		require.Equal(t, pushv1.PushKind_PUSH_KIND_REQUEST_POSITION, req.GetKind())
		require.Equal(t, map[string]string{"trip_id": tripID}, req.GetData())

		md, ok := metadata.FromOutgoingContext(ctx)
		require.True(t, ok)
		require.Equal(t, []string{"keep"}, md.Get("test-header"))
		traceparent := md.Get("traceparent")
		require.Len(t, traceparent, 1)
		require.Contains(t, traceparent[0], span.SpanContext().TraceID().String())
		require.Contains(t, traceparent[0], span.SpanContext().SpanID().String())

		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.Positive(t, time.Until(deadline))
		require.LessOrEqual(t, time.Until(deadline), client.timeout)
		return &pushv1.SendPushResponse{}, nil
	})

	require.NoError(t, client.RequestPosition(ctx, tripID, driverID))
}

func TestRequestPositionRecordsDistinctGRPCStatuses(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	client, service := testClient(t, provider.Meter("test"))

	statuses := []codes.Code{codes.OK, codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted}
	for _, code := range statuses {
		service.EXPECT().SendPush(gomock.Any(), gomock.Any()).Return(nil, status.Error(code, "stub result"))
		err := client.RequestPosition(t.Context(), tripID, driverID)
		require.Equal(t, code, status.Code(err))
		if code != codes.OK {
			require.ErrorContains(t, err, code.String())
			var failure interface{ GRPCCode() string }
			require.ErrorAs(t, err, &failure)
			require.Equal(t, code.String(), failure.GRPCCode())
		}
	}

	var collected metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(t.Context(), &collected))
	require.Len(t, collected.ScopeMetrics, 1)
	metrics := collected.ScopeMetrics[0].Metrics
	require.Len(t, metrics, 1)
	require.Equal(t, "rpc.client.duration", metrics[0].Name)
	require.Equal(t, "s", metrics[0].Unit)
	data, ok := metrics[0].Data.(metricdata.Histogram[float64])
	require.True(t, ok)
	require.Len(t, data.DataPoints, len(statuses))

	want := make([]int64, 0, len(statuses))
	for _, code := range statuses {
		want = append(want, int64(code))
	}
	got := make([]int64, 0, len(statuses))
	for _, point := range data.DataPoints {
		method, ok := point.Attributes.Value("rpc.method")
		require.True(t, ok)
		require.Equal(t, pushv1.PushService_SendPush_FullMethodName, method.AsString())
		code, ok := point.Attributes.Value("rpc.grpc.status_code")
		require.True(t, ok)
		require.EqualValues(t, 1, point.Count)
		got = append(got, code.AsInt64())
	}
	require.ElementsMatch(t, want, got)
}
