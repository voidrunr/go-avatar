package outbox

import (
	"context"
	"log/slog"
	"time"

	"github.com/voidrunr/go-avatar/internal/domain"
	"github.com/voidrunr/go-avatar/internal/telemetry"
)

type Repo interface {
	ClaimOutboxPending(ctx context.Context, limit int) ([]domain.OutboxEvent, error)
	MarkOutboxSent(ctx context.Context, id string) error
	MarkOutboxFailed(ctx context.Context, id string, next time.Time) error
}

type Publisher interface {
	Publish(ctx context.Context, event domain.OutboxEvent) error
}

type Worker struct {
	repo      Repo
	publisher Publisher
	log       *slog.Logger
	interval  time.Duration
	batch     int
}

func New(repo Repo, publisher Publisher, log *slog.Logger, interval time.Duration, batch int) *Worker {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	if batch <= 0 {
		batch = 20
	}
	return &Worker{repo: repo, publisher: publisher, log: log, interval: interval, batch: batch}
}

func (w *Worker) Run(ctx context.Context) {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		if err := w.PublishOnce(ctx); err != nil && ctx.Err() == nil {
			w.log.ErrorContext(ctx, "outbox publish", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (w *Worker) PublishOnce(ctx context.Context) error {
	events, err := w.repo.ClaimOutboxPending(ctx, w.batch)
	if err != nil {
		return err
	}
	for _, ev := range events {
		evCtx := telemetry.ExtractTraceParent(ctx, ev.TraceParent)
		if err := w.publisher.Publish(evCtx, ev); err != nil {
			next := time.Now().Add(backoff(ev.Attempts))
			w.log.ErrorContext(evCtx, "publish outbox event", "err", err, "event_id", ev.EventID, "attempts", ev.Attempts)
			_ = w.repo.MarkOutboxFailed(ctx, ev.ID, next)
			continue
		}
		if err := w.repo.MarkOutboxSent(ctx, ev.ID); err != nil {
			w.log.ErrorContext(evCtx, "mark outbox sent", "err", err, "event_id", ev.EventID)
		}
	}
	return nil
}

func backoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	d := time.Duration(attempts) * time.Second
	if d > 30*time.Second {
		return 30 * time.Second
	}
	return d
}
