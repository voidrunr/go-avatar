package valkey

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/voidrunr/go-avatar/internal/resilience"
)

func TestRecordCancellationReleasesHalfOpenSlot(t *testing.T) {
	now := time.Unix(1000, 0)
	breaker := resilience.New(resilience.Config{
		MaxFailures: 1,
		OpenTimeout: time.Second,
		Now:         func() time.Time { return now },
	})
	cache := &Cache{breaker: breaker}
	permit, err := breaker.Allow()
	if err != nil {
		t.Fatalf("allow: %v", err)
	}
	cache.record(context.Background(), permit, errors.New("valkey down"))
	if breaker.State() != resilience.StateOpen {
		t.Fatalf("state=%v", breaker.State())
	}
	now = now.Add(2 * time.Second)
	permit, err = breaker.Allow()
	if err != nil {
		t.Fatalf("probe allow: %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	cache.record(canceled, permit, context.Canceled)
	if breaker.State() != resilience.StateHalfOpen {
		t.Fatalf("state=%v", breaker.State())
	}
	permit, err = breaker.Allow()
	if err != nil {
		t.Fatalf("allow after cancel: %v", err)
	}
	cache.record(context.Background(), permit, nil)
	if breaker.State() != resilience.StateClosed {
		t.Fatalf("state=%v", breaker.State())
	}
}
