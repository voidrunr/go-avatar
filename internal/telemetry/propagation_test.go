package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

func installTestPropagator() {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
}

func TestTraceParentRoundTrip(t *testing.T) {
	installTestPropagator()

	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	if err != nil {
		t.Fatal(err)
	}
	spanID, err := trace.SpanIDFromHex("00f067aa0ba902b7")
	if err != nil {
		t.Fatal(err)
	}
	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: trace.FlagsSampled,
	})
	parent := trace.ContextWithSpanContext(context.Background(), sc)

	traceparent := InjectTraceParent(parent)
	if traceparent == "" {
		t.Fatal("empty traceparent")
	}
	extracted := trace.SpanContextFromContext(ExtractTraceParent(context.Background(), traceparent))
	if !extracted.IsValid() || !extracted.IsRemote() {
		t.Fatalf("extracted valid=%v remote=%v", extracted.IsValid(), extracted.IsRemote())
	}
	if extracted.TraceID() != traceID {
		t.Fatalf("trace id=%s want %s", extracted.TraceID(), traceID)
	}
	if extracted.SpanID() != spanID {
		t.Fatalf("span id=%s want %s", extracted.SpanID(), spanID)
	}
	if extracted.TraceFlags() != trace.FlagsSampled {
		t.Fatalf("trace flags=%s", extracted.TraceFlags())
	}
}

func TestTraceParentEmptyAndInvalidValues(t *testing.T) {
	installTestPropagator()

	base := context.Background()
	if got := InjectTraceParent(base); got != "" {
		t.Fatalf("injected=%q", got)
	}
	if got := ExtractTraceParent(base, ""); got != base {
		t.Fatal("empty traceparent changed context")
	}
	for _, traceparent := range []string{
		"not-a-traceparent",
		"00-00000000000000000000000000000000-0000000000000000-01",
		"00-4bf92f3577b34da6a3ce929d0e0e4736-0000000000000000-01",
	} {
		ctx := ExtractTraceParent(base, traceparent)
		if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
			t.Fatalf("traceparent=%q produced valid span context %v", traceparent, sc)
		}
	}
}
