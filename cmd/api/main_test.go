package main

import (
	"context"
	"errors"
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
