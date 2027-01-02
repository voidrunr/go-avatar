package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/voidrunr/go-avatar/internal/telemetry"
)

func workerTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestWaitForWorker(t *testing.T) {
	t.Parallel()
	metricsErr := make(chan error, 1)
	consumeErr := make(chan error, 1)

	t.Run("context canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err, returned := waitForWorker(ctx, metricsErr, consumeErr, workerTestLogger())
		if err != nil || returned {
			t.Fatalf("err=%v returned=%v", err, returned)
		}
	})

	t.Run("metrics error", func(t *testing.T) {
		want := errors.New("bind failed")
		metrics := make(chan error, 1)
		metrics <- want
		err, returned := waitForWorker(context.Background(), metrics, consumeErr, workerTestLogger())
		if !errors.Is(err, want) || returned {
			t.Fatalf("err=%v returned=%v", err, returned)
		}
	})

	t.Run("consume error", func(t *testing.T) {
		want := errors.New("broker down")
		consume := make(chan error, 1)
		consume <- want
		err, returned := waitForWorker(context.Background(), metricsErr, consume, workerTestLogger())
		if !errors.Is(err, want) || !returned {
			t.Fatalf("err=%v returned=%v", err, returned)
		}
	})

}

func TestAwaitWorkerConsumer(t *testing.T) {
	t.Parallel()
	existing := errors.New("metrics failed")
	consumeErr := make(chan error, 1)
	consumeErr <- errors.New("consume failed")
	if err := awaitWorkerConsumer(context.Background(), consumeErr, existing); !errors.Is(err, existing) {
		t.Fatalf("err=%v", err)
	}

	consumeErr = make(chan error, 1)
	consumeErr <- errors.New("consume failed")
	if err := awaitWorkerConsumer(context.Background(), consumeErr, nil); err == nil || !strings.Contains(err.Error(), "consume failed") {
		t.Fatalf("err=%v", err)
	}

	consumeErr = make(chan error, 1)
	consumeErr <- nil
	if err := awaitWorkerConsumer(context.Background(), consumeErr, existing); !errors.Is(err, existing) {
		t.Fatalf("err=%v", err)
	}

	timeoutCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	consumeErr = make(chan error, 1)
	if err := awaitWorkerConsumer(timeoutCtx, consumeErr, nil); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "wait for consumer shutdown") {
		t.Fatalf("err=%v", err)
	}
	if err := awaitWorkerConsumer(timeoutCtx, consumeErr, existing); !errors.Is(err, existing) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v", err)
	}
}

func TestNewWorkerMux(t *testing.T) {
	t.Parallel()
	mux := newWorkerMux(telemetry.NewMetrics(), nil)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("healthz status=%d body=%q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("readyz status=%d body=%q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "go_goroutines") {
		t.Fatalf("metrics status=%d", rec.Code)
	}

	notReady := newWorkerMux(telemetry.NewMetrics(), func(context.Context) error {
		return errors.New("dependency down")
	})
	rec = httptest.NewRecorder()
	notReady.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("not ready status=%d", rec.Code)
	}
}

func TestRunReturnsDatabaseSetupError(t *testing.T) {
	t.Setenv("DATABASE_URI", "postgres://[::1")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("LOG_LEVEL", "error")

	err := run(workerTestLogger())
	if err == nil || !strings.Contains(err.Error(), "parse dsn") {
		t.Fatalf("err=%v", err)
	}
}

func TestRunWithTelemetryLogsRunErrorOnceBeforeShutdown(t *testing.T) {
	t.Setenv("DATABASE_URI", "postgres://[::1")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("SERVICE_NAME", "worker-test")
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
	for _, want := range []string{`"msg":"worker failed"`, `parse dsn`, `"service":"worker-test"`, `"environment":"test"`} {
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
			for _, want := range []string{`"msg":"worker telemetry setup failed"`, `"stage":"` + tt.wantStage + `"`} {
				if !strings.Contains(base, want) {
					t.Fatalf("base log missing %q: %s", want, base)
				}
			}
		})
	}
}
