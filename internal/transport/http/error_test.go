package httptransport

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/voidrunr/go-avatar/internal/domain"
	"go.opentelemetry.io/otel/trace"
)

type captureLogHandler struct {
	records  []slog.Record
	contexts []context.Context
}

func (h *captureLogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureLogHandler) Handle(ctx context.Context, record slog.Record) error {
	h.contexts = append(h.contexts, ctx)
	h.records = append(h.records, record.Clone())
	return nil
}

func (h *captureLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureLogHandler) WithGroup(string) slog.Handler      { return h }

func logAttrs(record slog.Record) map[string]string {
	attrs := make(map[string]string)
	record.Attrs(func(attr slog.Attr) bool {
		attrs[attr.Key] = attr.Value.String()
		return true
	})
	return attrs
}

func validSpanContext(t *testing.T) trace.SpanContext {
	t.Helper()
	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	if err != nil {
		t.Fatal(err)
	}
	spanID, err := trace.SpanIDFromHex("00f067aa0ba902b7")
	if err != nil {
		t.Fatal(err)
	}
	return trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: trace.FlagsSampled,
	})
}

func TestWriteErrorLogsServerErrorWithRequestContext(t *testing.T) {
	t.Parallel()
	capture := &captureLogHandler{}
	handler := &Handler{log: slog.New(capture)}
	req := httptest.NewRequest(http.MethodGet, "/api/avatars/avatar-1", nil)
	spanContext := validSpanContext(t)
	req = req.WithContext(trace.ContextWithSpanContext(req.Context(), spanContext))
	rec := httptest.NewRecorder()

	handler.writeError(rec, req, errors.New("database failed"))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "internal error") {
		t.Fatalf("body=%q", rec.Body.String())
	}
	if len(capture.records) != 1 {
		t.Fatalf("records=%d", len(capture.records))
	}
	if capture.records[0].Message != "request error" {
		t.Fatalf("message=%q", capture.records[0].Message)
	}
	if got := trace.SpanContextFromContext(capture.contexts[0]); got.TraceID() != spanContext.TraceID() || got.SpanID() != spanContext.SpanID() {
		t.Fatalf("context span=%v want=%v", got, spanContext)
	}
	attrs := logAttrs(capture.records[0])
	if attrs["status"] != "500" || attrs["method"] != http.MethodGet || attrs["path"] != "/api/avatars/avatar-1" {
		t.Fatalf("attrs=%v", attrs)
	}
}

func TestWriteErrorDoesNotLogClientErrors(t *testing.T) {
	t.Parallel()
	capture := &captureLogHandler{}
	handler := &Handler{log: slog.New(capture)}
	req := httptest.NewRequest(http.MethodGet, "/api/avatars/missing", nil)
	rec := httptest.NewRecorder()

	handler.writeError(rec, req, domain.ErrNotFound)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d", rec.Code)
	}
	if len(capture.records) != 0 {
		t.Fatalf("records=%d", len(capture.records))
	}
}
