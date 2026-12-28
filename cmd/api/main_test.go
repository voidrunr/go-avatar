package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/voidrunr/go-avatar/internal/domain"
	"github.com/voidrunr/go-avatar/internal/telemetry"
	"go.opentelemetry.io/otel"
)

type fakePublisher struct {
	err error
}

func (f fakePublisher) Publish(context.Context, domain.OutboxEvent) error { return f.err }

func TestTracedPublisher(t *testing.T) {
	t.Parallel()
	metrics := telemetry.NewMetrics()
	publisher := tracedPublisher{
		inner:   fakePublisher{},
		tracer:  otel.Tracer("test"),
		metrics: metrics,
	}
	if err := publisher.Publish(context.Background(), domain.OutboxEvent{EventID: "e1"}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if got := testutil.ToFloat64(metrics.OutboxPublished); got != 1 {
		t.Fatalf("published=%v", got)
	}

	metrics = telemetry.NewMetrics()
	publisher = tracedPublisher{
		inner:   fakePublisher{err: errors.New("publish failed")},
		tracer:  otel.Tracer("test"),
		metrics: metrics,
	}
	if err := publisher.Publish(context.Background(), domain.OutboxEvent{EventID: "e2"}); err == nil {
		t.Fatal("expected publish error")
	}
	if got := testutil.ToFloat64(metrics.OutboxFailed); got != 1 {
		t.Fatalf("failed=%v", got)
	}
}

func TestWaitForAPI(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	t.Run("context canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := waitForAPI(ctx, make(chan error, 1), log); err != nil {
			t.Fatalf("err=%v", err)
		}
	})

	t.Run("server error", func(t *testing.T) {
		want := errors.New("listen failed")
		serverErr := make(chan error, 1)
		serverErr <- want
		if err := waitForAPI(context.Background(), serverErr, log); !errors.Is(err, want) {
			t.Fatalf("err=%v", err)
		}
	})
}

func TestRunReturnsDatabaseSetupError(t *testing.T) {
	t.Setenv("DATABASE_URI", "postgres://[::1")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("LOG_LEVEL", "error")

	err := run(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err == nil || !strings.Contains(err.Error(), "parse dsn") {
		t.Fatalf("err=%v", err)
	}
}

func TestRunWithTelemetryLogsRunErrorOnceBeforeShutdown(t *testing.T) {
	t.Setenv("DATABASE_URI", "postgres://[::1")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("SERVICE_NAME", "api-test")
	t.Setenv("ENVIRONMENT", "test")
	t.Setenv("LOG_LEVEL", "debug")

	var baseBuf bytes.Buffer
	baseLog := slog.New(slog.NewJSONHandler(&baseBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	var logBuf bytes.Buffer
	shutdownCalled := false
	shutdownLines := 0
	hooks := telemetryHooks{
		setupTraces: func(context.Context, telemetry.Config) (telemetry.Shutdown, error) {
			return func(context.Context) error { return nil }, nil
		},
		setupLogs: func(context.Context, telemetry.Config) (slog.Handler, telemetry.Shutdown, error) {
			return slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}), func(context.Context) error {
				shutdownCalled = true
				shutdownLines = strings.Count(logBuf.String(), "\n")
				return nil
			}, nil
		},
		newLog: func(_ string, handler slog.Handler, service, environment string) *slog.Logger {
			return slog.New(handler).With("service", service, "environment", environment)
		},
	}

	err := runWithTelemetry(baseLog, hooks)
	if err == nil || !strings.Contains(err.Error(), "parse dsn") {
		t.Fatalf("err=%v", err)
	}
	if !shutdownCalled {
		t.Fatal("shutdown logs was not called")
	}
	if shutdownLines != 1 {
		t.Fatalf("log lines before shutdown=%d, want 1: %s", shutdownLines, logBuf.String())
	}
	if baseBuf.Len() != 0 {
		t.Fatalf("base log used for runtime error: %s", baseBuf.String())
	}
	line := logBuf.String()
	for _, want := range []string{`"msg":"api failed"`, `parse dsn`, `"service":"api-test"`, `"environment":"test"`} {
		if !strings.Contains(line, want) {
			t.Fatalf("log line missing %q: %s", want, line)
		}
	}
}

func TestRunWithTelemetryLogsSetupErrorsThroughBaseLog(t *testing.T) {
	tests := []struct {
		name          string
		tracesErr     error
		logsErr       error
		wantStage     string
		wantErr       string
		wantSetupLogs bool
	}{
		{
			name:      "setup traces",
			tracesErr: errors.New("traces unavailable"),
			wantStage: "setup traces",
			wantErr:   "setup traces: traces unavailable",
		},
		{
			name:          "setup logs",
			logsErr:       errors.New("logs unavailable"),
			wantStage:     "setup logs",
			wantErr:       "setup logs: logs unavailable",
			wantSetupLogs: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var baseBuf bytes.Buffer
			baseLog := slog.New(slog.NewJSONHandler(&baseBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			logsCalled := false
			newLogCalled := false
			hooks := telemetryHooks{
				setupTraces: func(context.Context, telemetry.Config) (telemetry.Shutdown, error) {
					if tt.tracesErr != nil {
						return nil, tt.tracesErr
					}
					return func(context.Context) error { return nil }, nil
				},
				setupLogs: func(context.Context, telemetry.Config) (slog.Handler, telemetry.Shutdown, error) {
					logsCalled = true
					if tt.logsErr != nil {
						return nil, nil, tt.logsErr
					}
					return slog.NewJSONHandler(io.Discard, nil), func(context.Context) error { return nil }, nil
				},
				newLog: func(string, slog.Handler, string, string) *slog.Logger {
					newLogCalled = true
					return slog.New(slog.NewJSONHandler(io.Discard, nil))
				},
			}

			err := runWithTelemetry(baseLog, hooks)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err=%v, want %q", err, tt.wantErr)
			}
			if logsCalled != tt.wantSetupLogs {
				t.Fatalf("setupLogs called=%v, want %v", logsCalled, tt.wantSetupLogs)
			}
			if newLogCalled {
				t.Fatal("runtime logger created after telemetry setup error")
			}
			base := baseBuf.String()
			if got := strings.Count(base, "\n"); got != 1 {
				t.Fatalf("base log lines=%d, want 1: %s", got, base)
			}
			for _, want := range []string{`"msg":"api telemetry setup failed"`, `"stage":"` + tt.wantStage + `"`} {
				if !strings.Contains(base, want) {
					t.Fatalf("base log missing %q: %s", want, base)
				}
			}
		})
	}
}
