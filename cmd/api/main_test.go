package main

import (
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
