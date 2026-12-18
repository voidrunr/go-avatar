package outbox

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/voidrunr/go-avatar/internal/domain"
)

type fakeRepo struct {
	events      []domain.OutboxEvent
	claimErr    error
	sent        []string
	failed      []string
	nextAttempt time.Time
}

func (f *fakeRepo) ClaimOutboxPending(_ context.Context, limit int) ([]domain.OutboxEvent, error) {
	if f.claimErr != nil {
		return nil, f.claimErr
	}
	if limit < len(f.events) {
		return f.events[:limit], nil
	}
	return f.events, nil
}

func (f *fakeRepo) MarkOutboxSent(_ context.Context, id string) error {
	f.sent = append(f.sent, id)
	return nil
}

func (f *fakeRepo) MarkOutboxFailed(_ context.Context, id string, next time.Time) error {
	f.failed = append(f.failed, id)
	f.nextAttempt = next
	return nil
}

type fakePublisher struct {
	err    error
	events []domain.OutboxEvent
}

func (f *fakePublisher) Publish(_ context.Context, event domain.OutboxEvent) error {
	f.events = append(f.events, event)
	return f.err
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestPublishOnceMarksSent(t *testing.T) {
	t.Parallel()
	repo := &fakeRepo{events: []domain.OutboxEvent{
		{ID: "o1", EventID: "e1", Attempts: 0},
		{ID: "o2", EventID: "e2", Attempts: 2},
	}}
	publisher := &fakePublisher{}
	worker := New(repo, publisher, discardLogger(), time.Hour, 10)

	if err := worker.PublishOnce(context.Background()); err != nil {
		t.Fatalf("publish once: %v", err)
	}
	if len(publisher.events) != 2 {
		t.Fatalf("published=%d", len(publisher.events))
	}
	if len(repo.sent) != 2 || repo.sent[0] != "o1" || repo.sent[1] != "o2" {
		t.Fatalf("sent=%v", repo.sent)
	}
	if len(repo.failed) != 0 {
		t.Fatalf("failed=%v", repo.failed)
	}
}

func TestPublishOnceMarksFailed(t *testing.T) {
	t.Parallel()
	repo := &fakeRepo{events: []domain.OutboxEvent{{ID: "o1", EventID: "e1", Attempts: 3}}}
	publisher := &fakePublisher{err: errors.New("broker down")}
	worker := New(repo, publisher, discardLogger(), time.Hour, 10)

	if err := worker.PublishOnce(context.Background()); err != nil {
		t.Fatalf("publish once: %v", err)
	}
	if len(repo.sent) != 0 {
		t.Fatalf("sent=%v", repo.sent)
	}
	if len(repo.failed) != 1 || repo.failed[0] != "o1" {
		t.Fatalf("failed=%v", repo.failed)
	}
	if repo.nextAttempt.Before(time.Now().Add(2 * time.Second)) {
		t.Fatalf("next attempt too soon: %v", repo.nextAttempt)
	}
}

func TestPublishOnceClaimError(t *testing.T) {
	t.Parallel()
	want := errors.New("database down")
	worker := New(&fakeRepo{claimErr: want}, &fakePublisher{}, discardLogger(), time.Hour, 10)

	if err := worker.PublishOnce(context.Background()); !errors.Is(err, want) {
		t.Fatalf("err=%v", err)
	}
}

func TestBackoff(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		attempts int
		want     time.Duration
	}{
		{name: "zero", attempts: 0, want: time.Second},
		{name: "negative", attempts: -3, want: time.Second},
		{name: "three", attempts: 3, want: 3 * time.Second},
		{name: "capped", attempts: 100, want: 30 * time.Second},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := backoff(tt.attempts); got != tt.want {
				t.Fatalf("got=%v want=%v", got, tt.want)
			}
		})
	}
}
