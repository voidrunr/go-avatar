package logger

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"
)

func TestNewLevels(t *testing.T) {
	t.Parallel()
	tests := []struct {
		level string
		debug bool
		info  bool
	}{
		{level: "debug", debug: true, info: true},
		{level: "info", debug: false, info: true},
		{level: "warn", debug: false, info: false},
		{level: "error", debug: false, info: false},
		{level: "unknown", debug: false, info: true},
	}
	for _, tt := range tests {
		t.Run(tt.level, func(t *testing.T) {
			t.Parallel()
			log := New(tt.level)
			if log == nil {
				t.Fatal("nil logger")
			}
			if got := log.Enabled(context.Background(), slog.LevelDebug); got != tt.debug {
				t.Fatalf("debug=%v want=%v", got, tt.debug)
			}
			if got := log.Enabled(context.Background(), slog.LevelInfo); got != tt.info {
				t.Fatalf("info=%v want=%v", got, tt.info)
			}
		})
	}
}

type captureHandler struct {
	enabled bool
	err     error
	records []slog.Record
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool {
	return h.enabled
}

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	h.records = append(h.records, r.Clone())
	return h.err
}

func (h *captureHandler) WithAttrs([]slog.Attr) slog.Handler {
	return h
}

func (h *captureHandler) WithGroup(string) slog.Handler {
	return h
}

func recordAttrs(r slog.Record) map[string]string {
	attrs := make(map[string]string)
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	return attrs
}

func TestTraceHandlerAddsTraceAttributes(t *testing.T) {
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
	ctx := trace.ContextWithSpanContext(context.Background(), sc)
	inner := &captureHandler{enabled: true}
	handler := &traceHandler{inner: inner}
	record := slog.NewRecord(time.Now(), slog.LevelInfo, "message", 0)

	if err := handler.Handle(ctx, record); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if len(inner.records) != 1 {
		t.Fatalf("records=%d", len(inner.records))
	}
	attrs := recordAttrs(inner.records[0])
	if attrs["trace_id"] != traceID.String() {
		t.Fatalf("trace_id=%q", attrs["trace_id"])
	}
	if attrs["span_id"] != spanID.String() {
		t.Fatalf("span_id=%q", attrs["span_id"])
	}
}

func TestTraceHandlerSkipsInvalidSpanContext(t *testing.T) {
	inner := &captureHandler{enabled: true}
	handler := &traceHandler{inner: inner}
	record := slog.NewRecord(time.Now(), slog.LevelInfo, "message", 0)
	invalidCtx := trace.ContextWithSpanContext(context.Background(), trace.SpanContext{})

	for _, ctx := range []context.Context{context.Background(), invalidCtx} {
		inner.records = nil
		if err := handler.Handle(ctx, record); err != nil {
			t.Fatalf("handle: %v", err)
		}
		if len(inner.records) != 1 {
			t.Fatalf("records=%d", len(inner.records))
		}
		attrs := recordAttrs(inner.records[0])
		if _, ok := attrs["trace_id"]; ok {
			t.Fatalf("unexpected trace_id in attrs=%v", attrs)
		}
		if _, ok := attrs["span_id"]; ok {
			t.Fatalf("unexpected span_id in attrs=%v", attrs)
		}
	}
}

func TestMultiHandlerCallsEnabledHandlersAndJoinsErrors(t *testing.T) {
	firstErr := errors.New("first handler failed")
	secondErr := errors.New("second handler failed")
	first := &captureHandler{enabled: true, err: firstErr}
	second := &captureHandler{enabled: true, err: secondErr}
	disabled := &captureHandler{enabled: false}
	handler := &multiHandler{handlers: []slog.Handler{first, second, disabled}}
	record := slog.NewRecord(time.Now(), slog.LevelInfo, "message", 0)

	err := handler.Handle(context.Background(), record)
	if !errors.Is(err, firstErr) || !errors.Is(err, secondErr) {
		t.Fatalf("err=%v", err)
	}
	if len(first.records) != 1 || len(second.records) != 1 {
		t.Fatalf("records first=%d second=%d", len(first.records), len(second.records))
	}
	if len(disabled.records) != 0 {
		t.Fatalf("disabled handler called %d times", len(disabled.records))
	}
}

func TestNewWithOTLPMultiHandler(t *testing.T) {
	otlp := &captureHandler{enabled: true}
	log := NewWithOTLP("info", otlp, "go-avatar-api", "test")
	if log == nil {
		t.Fatal("nil logger")
	}
	if !log.Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("info level disabled")
	}
}

func TestTraceHandlerWithAttrsAndGroup(t *testing.T) {
	t.Parallel()
	inner := &captureHandler{enabled: true}
	handler := &traceHandler{inner: inner}

	withAttrs, ok := handler.WithAttrs([]slog.Attr{slog.String("key", "value")}).(*traceHandler)
	if !ok || withAttrs.inner != inner {
		t.Fatalf("unexpected WithAttrs result: %#v", withAttrs)
	}
	withGroup, ok := handler.WithGroup("group").(*traceHandler)
	if !ok || withGroup.inner != inner {
		t.Fatalf("unexpected WithGroup result: %#v", withGroup)
	}
}

func TestMultiHandlerEnabled(t *testing.T) {
	t.Parallel()
	disabled := &multiHandler{handlers: []slog.Handler{&captureHandler{enabled: false}, &captureHandler{enabled: false}}}
	if disabled.Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("disabled handler reported enabled")
	}
	enabled := &multiHandler{handlers: []slog.Handler{&captureHandler{enabled: false}, &captureHandler{enabled: true}}}
	if !enabled.Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("enabled handler reported disabled")
	}
}

func TestMultiHandlerWithAttrsAndGroup(t *testing.T) {
	t.Parallel()
	first := &captureHandler{enabled: true}
	second := &captureHandler{enabled: true}
	handler := &multiHandler{handlers: []slog.Handler{first, second}}

	withAttrs, ok := handler.WithAttrs([]slog.Attr{slog.String("key", "value")}).(*multiHandler)
	if !ok || len(withAttrs.handlers) != 2 {
		t.Fatalf("unexpected WithAttrs result: %#v", withAttrs)
	}
	withGroup, ok := handler.WithGroup("group").(*multiHandler)
	if !ok || len(withGroup.handlers) != 2 {
		t.Fatalf("unexpected WithGroup result: %#v", withGroup)
	}
}
