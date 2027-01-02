package resilience

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestNilBreakerAllows(t *testing.T) {
	t.Parallel()
	var b *Breaker
	permit, err := b.Allow()
	if err != nil || permit != nil {
		t.Fatalf("allow permit=%v err=%v", permit, err)
	}
	permit.Success()
	permit.Failure()
	permit.Cancel()
	if b.State() != StateClosed {
		t.Fatalf("state=%v", b.State())
	}
	if b.Name() != "" {
		t.Fatalf("name=%q", b.Name())
	}
	if got := State(42).String(); got != "unknown" {
		t.Fatalf("string=%q", got)
	}
}

func TestBreakerOpensAfterMaxFailuresAndRecovers(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0)
	breaker := New(Config{
		Name:        "test",
		MaxFailures: 2,
		OpenTimeout: 10 * time.Second,
		Now:         func() time.Time { return now },
	})
	if breaker.Name() != "test" {
		t.Fatalf("name=%q", breaker.Name())
	}
	if breaker.State() != StateClosed || StateClosed.String() != "closed" {
		t.Fatal("expected closed state")
	}
	permit, err := breaker.Allow()
	if err != nil {
		t.Fatalf("allow: %v", err)
	}
	permit.Failure()
	if breaker.State() != StateClosed {
		t.Fatalf("state=%v", breaker.State())
	}
	permit, err = breaker.Allow()
	if err != nil {
		t.Fatalf("allow: %v", err)
	}
	permit.Failure()
	if breaker.State() != StateOpen || StateOpen.String() != "open" {
		t.Fatalf("state=%v", breaker.State())
	}
	if _, err := breaker.Allow(); !errors.Is(err, ErrOpen) {
		t.Fatalf("err=%v", err)
	}
	now = now.Add(11 * time.Second)
	probe, err := breaker.Allow()
	if err != nil {
		t.Fatalf("half-open allow: %v", err)
	}
	if breaker.State() != StateHalfOpen || StateHalfOpen.String() != "half-open" {
		t.Fatalf("state=%v", breaker.State())
	}
	if _, err := breaker.Allow(); !errors.Is(err, ErrOpen) {
		t.Fatalf("second half-open allow err=%v", err)
	}
	probe.Success()
	if breaker.State() != StateClosed {
		t.Fatalf("state=%v", breaker.State())
	}
}

func TestBreakerHalfOpenFailureReopens(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0)
	breaker := New(Config{MaxFailures: 1, OpenTimeout: time.Second, Now: func() time.Time { return now }})
	permit, err := breaker.Allow()
	if err != nil {
		t.Fatalf("allow: %v", err)
	}
	permit.Failure()
	if breaker.State() != StateOpen {
		t.Fatalf("state=%v", breaker.State())
	}
	if _, err := breaker.Allow(); !errors.Is(err, ErrOpen) {
		t.Fatalf("err=%v", err)
	}
	now = now.Add(2 * time.Second)
	probe, err := breaker.Allow()
	if err != nil {
		t.Fatalf("allow: %v", err)
	}
	probe.Failure()
	if breaker.State() != StateOpen {
		t.Fatalf("state=%v", breaker.State())
	}
}

func TestBreakerHalfOpenMultipleProbes(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0)
	breaker := New(Config{MaxFailures: 1, OpenTimeout: time.Second, HalfOpenMax: 2, Now: func() time.Time { return now }})
	permit, _ := breaker.Allow()
	permit.Failure()
	now = now.Add(2 * time.Second)
	first, err := breaker.Allow()
	if err != nil {
		t.Fatalf("first probe: %v", err)
	}
	second, err := breaker.Allow()
	if err != nil {
		t.Fatalf("second probe: %v", err)
	}
	if _, err := breaker.Allow(); !errors.Is(err, ErrOpen) {
		t.Fatalf("third probe err=%v", err)
	}
	first.Success()
	if breaker.State() != StateHalfOpen {
		t.Fatalf("state=%v", breaker.State())
	}
	second.Success()
	if breaker.State() != StateClosed {
		t.Fatalf("state=%v", breaker.State())
	}
}

func TestBreakerHalfOpenCancelReleasesSlot(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0)
	breaker := New(Config{MaxFailures: 1, OpenTimeout: time.Second, Now: func() time.Time { return now }})
	permit, _ := breaker.Allow()
	permit.Failure()
	now = now.Add(2 * time.Second)

	probe, err := breaker.Allow()
	if err != nil {
		t.Fatalf("probe allow: %v", err)
	}
	if _, err := breaker.Allow(); !errors.Is(err, ErrOpen) {
		t.Fatalf("second probe should be limited, err=%v", err)
	}
	probe.Cancel()
	if breaker.State() != StateHalfOpen {
		t.Fatalf("cancel changed state to %v", breaker.State())
	}
	next, err := breaker.Allow()
	if err != nil {
		t.Fatalf("allow after cancel: %v", err)
	}
	next.Success()
	if breaker.State() != StateClosed {
		t.Fatalf("state=%v", breaker.State())
	}
}

func TestBreakerStalePermitIgnored(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0)
	breaker := New(Config{MaxFailures: 1, OpenTimeout: time.Second, Now: func() time.Time { return now }})

	old, _ := breaker.Allow()
	old.Failure()
	if breaker.State() != StateOpen {
		t.Fatalf("state=%v", breaker.State())
	}
	now = now.Add(2 * time.Second)
	probe, err := breaker.Allow()
	if err != nil {
		t.Fatalf("probe allow: %v", err)
	}
	old.Success()
	if breaker.State() != StateHalfOpen {
		t.Fatalf("stale permit changed state to %v", breaker.State())
	}
	probe.Success()
	if breaker.State() != StateClosed {
		t.Fatalf("state=%v", breaker.State())
	}
}

func TestBreakerPermitIdempotent(t *testing.T) {
	t.Parallel()
	breaker := New(Config{MaxFailures: 2, OpenTimeout: time.Hour})
	permit, _ := breaker.Allow()
	permit.Failure()
	permit.Failure()
	permit.Success()
	permit.Cancel()
	if breaker.State() != StateClosed {
		t.Fatalf("state=%v", breaker.State())
	}
}

func TestBreakerCancelInClosedDoesNotResetFailures(t *testing.T) {
	t.Parallel()
	breaker := New(Config{MaxFailures: 2, OpenTimeout: time.Hour})
	first, _ := breaker.Allow()
	first.Failure()
	second, _ := breaker.Allow()
	second.Cancel()
	if breaker.State() != StateClosed {
		t.Fatalf("state=%v", breaker.State())
	}
	third, _ := breaker.Allow()
	third.Failure()
	if breaker.State() != StateOpen {
		t.Fatalf("state=%v", breaker.State())
	}
}

func TestBreakerDo(t *testing.T) {
	t.Parallel()
	breaker := New(Config{MaxFailures: 1, OpenTimeout: time.Hour})
	want := errors.New("boom")
	if err := breaker.Do(func() error { return want }); !errors.Is(err, want) {
		t.Fatalf("err=%v", err)
	}
	if err := breaker.Do(func() error { t.Fatal("must not run"); return nil }); !errors.Is(err, ErrOpen) {
		t.Fatalf("err=%v", err)
	}
}

func TestBreakerDefaults(t *testing.T) {
	t.Parallel()
	breaker := New(Config{})
	for i := 0; i < defaultMaxFailures-1; i++ {
		permit, _ := breaker.Allow()
		permit.Failure()
	}
	if breaker.State() != StateClosed {
		t.Fatalf("state=%v", breaker.State())
	}
	permit, _ := breaker.Allow()
	permit.Failure()
	if breaker.State() != StateOpen {
		t.Fatalf("state=%v", breaker.State())
	}
}

func TestIsCanceled(t *testing.T) {
	t.Parallel()
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if !IsCanceled(canceled, nil) {
		t.Fatal("canceled context should be reported as canceled")
	}
	if !IsCanceled(context.Background(), context.Canceled) {
		t.Fatal("context.Canceled error should be reported as canceled")
	}
	if IsCanceled(context.Background(), context.DeadlineExceeded) {
		t.Fatal("internal deadline exceeded should not be caller cancellation")
	}
	if IsCanceled(nil, nil) {
		t.Fatal("nil context and nil error should not be canceled")
	}
}

func TestBreakerConcurrentAccess(t *testing.T) {
	t.Parallel()
	breaker := New(Config{MaxFailures: 100, OpenTimeout: time.Millisecond})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				permit, err := breaker.Allow()
				if err == nil {
					if j%3 == 0 {
						permit.Cancel()
					} else if j%2 == 0 {
						permit.Failure()
					} else {
						permit.Success()
					}
				}
				_ = breaker.State()
			}
		}()
	}
	wg.Wait()
}
