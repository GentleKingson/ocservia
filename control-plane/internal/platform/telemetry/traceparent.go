package telemetry

import (
	"context"
	"crypto/rand"
	"strings"

	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// TraceID returns the trace ID of a valid v00 traceparent, or an empty string.
// Future versions and uppercase hexadecimal remain outside the accepted format.
func TraceID(value string) string {
	if len(value) != 55 || !strings.HasPrefix(value, "00-") {
		return ""
	}
	if flags := value[53:]; flags[0] != '0' || flags[1] < '0' || flags[1] > '3' {
		// Existing records allow reserved bits. Ignore them only when reading
		// the trace ID, never when propagating the original parent context.
		const lowerHex = "0123456789abcdef"
		if strings.IndexByte(lowerHex, flags[0]) < 0 || strings.IndexByte(lowerHex, flags[1]) < 0 {
			return ""
		}
		value = value[:53] + "00"
	}
	ctx := propagation.TraceContext{}.Extract(context.Background(), propagation.MapCarrier{"traceparent": value})
	if !trace.SpanContextFromContext(ctx).IsValid() {
		return ""
	}
	return value[3:35]
}

// NewTraceparent starts a trace for work without an incoming request context.
func NewTraceparent() string {
	var traceID trace.TraceID
	for !traceID.IsValid() {
		rand.Read(traceID[:])
	}
	var spanID trace.SpanID
	for !spanID.IsValid() {
		rand.Read(spanID[:])
	}
	return Traceparent(trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled,
	}))
}

// Traceparent returns the W3C traceparent for span without exporting tracestate.
func Traceparent(span trace.SpanContext) string {
	ctx := trace.ContextWithSpanContext(context.Background(), span)
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, carrier)
	return carrier.Get("traceparent")
}
