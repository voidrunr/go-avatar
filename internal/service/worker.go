package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/voidrunr/go-avatar/internal/domain"
	"github.com/voidrunr/go-avatar/internal/telemetry"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

type ProcessedRepo interface {
	IsProcessedEvent(ctx context.Context, eventID string) (bool, error)
	MarkProcessedEvent(ctx context.Context, eventID string) (bool, error)
}

type WorkerStore interface {
	Get(ctx context.Context, key string) ([]byte, string, error)
	Put(ctx context.Context, key string, contentType string, data []byte) error
}

type WorkerAvatarRepo interface {
	UpdateAvatarStatus(ctx context.Context, id string, status domain.AvatarStatus, processedKey string, errMsg string) error
}

type Worker struct {
	avatars   WorkerAvatarRepo
	processed ProcessedRepo
	store     WorkerStore
	log       *slog.Logger
	metrics   *telemetry.Metrics
}

func NewWorker(avatars WorkerAvatarRepo, processed ProcessedRepo, store WorkerStore, log *slog.Logger, metrics *telemetry.Metrics) *Worker {
	return &Worker{avatars: avatars, processed: processed, store: store, log: log, metrics: metrics}
}

func (w *Worker) Handle(ctx context.Context, payload []byte) error {
	var p domain.AvatarUploadedPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return fmt.Errorf("%w: decode payload: %w", domain.ErrPermanent, err)
	}
	if p.EventID == "" || p.AvatarID == "" || p.OriginalKey == "" {
		return fmt.Errorf("%w: invalid payload", domain.ErrPermanent)
	}

	done, err := w.processed.IsProcessedEvent(ctx, p.EventID)
	if err != nil {
		return fmt.Errorf("check processed: %w", err)
	}
	if done {
		w.log.InfoContext(ctx, "skip duplicate event", "event_id", p.EventID, "avatar_id", p.AvatarID)
		return nil
	}

	if err := w.avatars.UpdateAvatarStatus(ctx, p.AvatarID, domain.AvatarStatusProcessing, "", ""); err != nil {
		return fmt.Errorf("set processing: %w", err)
	}

	data, _, err := w.store.Get(ctx, p.OriginalKey)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			_ = w.avatars.UpdateAvatarStatus(ctx, p.AvatarID, domain.AvatarStatusFailed, "", err.Error())
			return fmt.Errorf("%w: get original: %w", domain.ErrPermanent, err)
		}
		return fmt.Errorf("get original: %w", err)
	}
	processed, ct, ext, err := processImage(ctx, data, p)
	if err != nil {
		_ = w.avatars.UpdateAvatarStatus(ctx, p.AvatarID, domain.AvatarStatusFailed, "", err.Error())
		return fmt.Errorf("%w: process avatar: %w", domain.ErrPermanent, err)
	}
	processedKey := fmt.Sprintf("avatars/%s/%s/processed%s", p.UserID, p.AvatarID, ext)
	if err := w.store.Put(ctx, processedKey, ct, processed); err != nil {
		return fmt.Errorf("put processed: %w", err)
	}
	if err := w.avatars.UpdateAvatarStatus(ctx, p.AvatarID, domain.AvatarStatusReady, processedKey, ""); err != nil {
		return fmt.Errorf("set ready: %w", err)
	}
	if _, err := w.processed.MarkProcessedEvent(ctx, p.EventID); err != nil {
		return fmt.Errorf("mark processed: %w", err)
	}
	w.log.InfoContext(ctx, "avatar processed", "avatar_id", p.AvatarID, "event_id", p.EventID, "processed_key", processedKey, "processed_bytes", len(processed))
	return nil
}

func processImage(ctx context.Context, data []byte, p domain.AvatarUploadedPayload) (processed []byte, ct, ext string, err error) {
	ctx, span := otel.Tracer("go-avatar/worker").Start(ctx, "image.process",
		trace.WithAttributes(
			attribute.String("avatar.id", p.AvatarID),
			attribute.String("image.content_type", p.ContentType),
			attribute.Int("image.bytes", len(data)),
		),
	)
	defer func() {
		telemetry.RecordSpanError(trace.SpanFromContext(ctx), err)
		span.End()
	}()
	return ProcessAvatar(data, p.ContentType)
}

func (w *Worker) HandleWithRetry(ctx context.Context, payload []byte, maxAttempts int) (retErr error) {
	started := time.Now()
	defer func() {
		w.metrics.RecordAvatarProcessing(started, retErr)
	}()
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	var err error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		err = w.Handle(ctx, payload)
		if err == nil {
			return nil
		}
		if errors.Is(err, domain.ErrPermanent) || ctx.Err() != nil || attempt == maxAttempts {
			return err
		}
		backoff := time.Duration(1<<(attempt-1)) * 200 * time.Millisecond
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
	}
	return err
}
