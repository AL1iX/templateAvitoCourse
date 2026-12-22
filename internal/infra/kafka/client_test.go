package kafka

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

func TestForwardedTraceUsesCurrentPublishSpan(t *testing.T) {
	const traceparent = "traceparent"
	const incoming = "00-59747046c5f44fa78072aa47ac7ff15f-1234567890abcdef-01"
	carrier := headerCarrier{
		{Key: traceparent, Value: []byte(incoming)},
		{Key: "content-type", Value: []byte("application/json")},
	}
	propagator := propagation.TraceContext{}
	parent := propagator.Extract(t.Context(), &carrier)
	provider := sdktrace.NewTracerProvider()
	ctx, span := provider.Tracer("test").Start(parent, "publish")
	defer span.End()
	propagator.Inject(ctx, &carrier)

	forwarded := trace.SpanContextFromContext(propagator.Extract(t.Context(), &carrier))
	require.Equal(t, span.SpanContext().TraceID(), forwarded.TraceID())
	require.Equal(t, span.SpanContext().SpanID(), forwarded.SpanID())
	require.NotEqual(t, strings.Split(incoming, "-")[2], forwarded.SpanID().String())
	require.Equal(t, "application/json", carrier.Get("content-type"))
	require.Len(t, carrier, 2)
}
