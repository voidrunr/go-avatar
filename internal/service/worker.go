package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/voidrunr/go-avatar/internal/domain"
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
}

func NewWorker(avatars WorkerAvatarRepo, processed ProcessedRepo, store WorkerStore, log *slog.Logger) *Worker {
	return &Worker{avatars: avatars, processed: processed, store: store, log: log}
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
		w.log.Info("skip duplicate event", "event_id", p.EventID, "avatar_id", p.AvatarID)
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
	processed, ct, ext, err := ProcessAvatar(data, p.ContentType)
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
	w.log.Info("avatar processed", "avatar_id", p.AvatarID, "event_id", p.EventID, "processed_key", processedKey)
	return nil
}

func (w *Worker) HandleWithRetry(ctx context.Context, payload []byte, maxAttempts int) error {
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
