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

type captureState struct {
	records []slog.Record
}

type captureFrame struct {
	name  string
	attrs []slog.Attr
}

type captureHandler struct {
	enabled bool
	err     error
	state   *captureState
	frames  []captureFrame
}

func (h *captureHandler) getState() *captureState {
	if h.state == nil {
		h.state = &captureState{}
	}
	return h.state
}

func (h *captureHandler) recorded() []slog.Record {
	return h.getState().records
}

func (h *captureHandler) reset() {
	h.getState().records = nil
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool {
	return h.enabled
}

func (h *captureHandler) clone() *captureHandler {
	c := *h
	c.state = h.getState()
	c.frames = make([]captureFrame, len(h.frames))
	for i, frame := range h.frames {
		c.frames[i] = captureFrame{
			name:  frame.name,
			attrs: append([]slog.Attr(nil), frame.attrs...),
		}
	}
	if len(c.frames) == 0 {
		c.frames = []captureFrame{{}}
	}
	return &c
}

func (h *captureHandler) Handle(_ context.Context, r slog.Record) error {
	r = r.Clone()
	if attrs := bufferedAttrs(h.frames); len(attrs) > 0 {
		r.AddAttrs(attrs...)
	}
	state := h.getState()
	state.records = append(state.records, r)
	return h.err
}

func (h *captureHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	c := h.clone()
	last := len(c.frames) - 1
	c.frames[last].attrs = append(c.frames[last].attrs, attrs...)
	return c
}

func (h *captureHandler) WithGroup(name string) slog.Handler {
	c := h.clone()
	c.frames = append(c.frames, captureFrame{name: name})
	return c
}

func bufferedAttrs(frames []captureFrame) []slog.Attr {
	if len(frames) == 0 {
		return nil
	}
	attrs := append([]slog.Attr(nil), frames[0].attrs...)
	var child []slog.Attr
	for i := len(frames) - 1; i >= 1; i-- {
		values := make([]any, 0, len(frames[i].attrs)+len(child))
		for _, attr := range frames[i].attrs {
			values = append(values, attr)
		}
		for _, attr := range child {
			values = append(values, attr)
		}
		child = []slog.Attr{slog.Group(frames[i].name, values...)}
	}
	return append(attrs, child...)
}

func flattenRecordAttrs(r slog.Record) map[string]string {
	attrs := make(map[string]string)
	var walk func(prefix string, attr slog.Attr)
	walk = func(prefix string, attr slog.Attr) {
		attr.Value = attr.Value.Resolve()
		key := attr.Key
		if prefix != "" {
			key = prefix + "." + key
		}
		if attr.Value.Kind() == slog.KindGroup {
			for _, child := range attr.Value.Group() {
				walk(key, child)
			}
			return
		}
		attrs[key] = attr.Value.String()
	}
	r.Attrs(func(attr slog.Attr) bool {
		walk("", attr)
		return true
	})
	return attrs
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
	records := inner.recorded()
	if len(records) != 1 {
		t.Fatalf("records=%d", len(records))
	}
	attrs := recordAttrs(records[0])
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
		inner.reset()
		if err := handler.Handle(ctx, record); err != nil {
			t.Fatalf("handle: %v", err)
		}
		records := inner.recorded()
		if len(records) != 1 {
			t.Fatalf("records=%d", len(records))
		}
		attrs := recordAttrs(records[0])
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
	firstRecords := first.recorded()
	secondRecords := second.recorded()
	if len(firstRecords) != 1 || len(secondRecords) != 1 {
		t.Fatalf("records first=%d second=%d", len(firstRecords), len(secondRecords))
	}
	if disabledRecords := disabled.recorded(); len(disabledRecords) != 0 {
		t.Fatalf("disabled handler called %d times", len(disabledRecords))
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
	log := slog.New(handler).With("service", "api").WithGroup("request").With("id", "r1").WithGroup("inner").With("attempt", 2)

	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	if err != nil {
		t.Fatal(err)
	}
	spanID, err := trace.SpanIDFromHex("00f067aa0ba902b7")
	if err != nil {
		t.Fatal(err)
	}
	sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled})
	log.InfoContext(trace.ContextWithSpanContext(context.Background(), sc), "message")

	records := inner.recorded()
	if len(records) != 1 {
		t.Fatalf("records=%d", len(records))
	}
	attrs := flattenRecordAttrs(records[0])
	if attrs["service"] != "api" || attrs["request.id"] != "r1" || attrs["request.inner.attempt"] != "2" {
		t.Fatalf("attrs=%v", attrs)
	}
	if attrs["trace_id"] != traceID.String() || attrs["span_id"] != "00f067aa0ba902b7" {
		t.Fatalf("attrs=%v", attrs)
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
	log := slog.New(handler).With("service", "api").WithGroup("request").With("id", "r1").WithGroup("inner").With("attempt", 2)
	log.InfoContext(context.Background(), "message")

	for name, inner := range map[string]*captureHandler{"first": first, "second": second} {
		records := inner.recorded()
		if len(records) != 1 {
			t.Fatalf("%s records=%d", name, len(records))
		}
		attrs := flattenRecordAttrs(records[0])
		if attrs["service"] != "api" || attrs["request.id"] != "r1" || attrs["request.inner.attempt"] != "2" {
			t.Fatalf("%s attrs=%v", name, attrs)
		}
	}
}
