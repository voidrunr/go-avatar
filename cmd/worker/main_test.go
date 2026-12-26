package main

import (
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
	mux := newWorkerMux(telemetry.NewMetrics())

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("healthz status=%d body=%q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "go_goroutines") {
		t.Fatalf("metrics status=%d", rec.Code)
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
