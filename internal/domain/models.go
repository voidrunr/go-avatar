package domain

import (
	"context"
	"errors"
	"time"
)

type AvatarStatus string

const (
	AvatarStatusPending    AvatarStatus = "pending"
	AvatarStatusProcessing AvatarStatus = "processing"
	AvatarStatusReady      AvatarStatus = "ready"
	AvatarStatusFailed     AvatarStatus = "failed"
)

var (
	ErrNotFound         = errors.New("not found")
	ErrUnauthorized     = errors.New("unauthorized")
	ErrForbidden        = errors.New("forbidden")
	ErrConflict         = errors.New("conflict")
	ErrInvalidInput     = errors.New("invalid input")
	ErrRateLimited      = errors.New("rate limited")
	ErrUnsupportedMedia = errors.New("unsupported media type")
	ErrAvatarNotReady   = errors.New("avatar not ready")
)

type User struct {
	ID           string    `json:"id"`
	Login        string    `json:"login"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"created_at"`
}

type Avatar struct {
	ID           string       `json:"id"`
	UserID       string       `json:"user_id"`
	Status       AvatarStatus `json:"status"`
	OriginalName string       `json:"original_name"`
	ContentType  string       `json:"content_type"`
	Size         int64        `json:"size"`
	OriginalKey  string       `json:"-"`
	ProcessedKey string       `json:"-"`
	Error        string       `json:"error,omitempty"`
	CreatedAt    time.Time    `json:"created_at"`
	UpdatedAt    time.Time    `json:"updated_at"`
}

type OutboxEvent struct {
	ID          string
	EventID     string
	AggregateID string
	EventType   string
	Payload     []byte
	Status      string
	Attempts    int
	AvailableAt time.Time
	CreatedAt   time.Time
}

type AvatarUploadedPayload struct {
	EventID     string `json:"event_id"`
	AvatarID    string `json:"avatar_id"`
	UserID      string `json:"user_id"`
	OriginalKey string `json:"original_key"`
	ContentType string `json:"content_type"`
}

type UserRepository interface {
	Create(ctx context.Context, user User) error
	GetByLogin(ctx context.Context, login string) (User, error)
	GetByID(ctx context.Context, id string) (User, error)
}

type AvatarRepository interface {
	Create(ctx context.Context, avatar Avatar) error
	GetByID(ctx context.Context, id string) (Avatar, error)
	ListByUser(ctx context.Context, userID string) ([]Avatar, error)
	UpdateStatus(ctx context.Context, id string, status AvatarStatus, processedKey string, errMsg string) error
	Delete(ctx context.Context, id string, userID string) error
	EnsureShareToken(ctx context.Context, id, userID, newToken string) (string, error)
	RevokeShareToken(ctx context.Context, id, userID string) error
	GetByShareToken(ctx context.Context, token string) (Avatar, error)
}

type OutboxRepository interface {
	Create(ctx context.Context, event OutboxEvent) error
	ClaimPending(ctx context.Context, limit int) ([]OutboxEvent, error)
	MarkSent(ctx context.Context, id string) error
	MarkFailed(ctx context.Context, id string, next time.Time) error
}

type ProcessedEventRepository interface {
	MarkProcessed(ctx context.Context, eventID string) (bool, error)
}

type ObjectStorage interface {
	Put(ctx context.Context, key string, contentType string, data []byte) error
	Get(ctx context.Context, key string) ([]byte, string, error)
	Delete(ctx context.Context, key string) error
	PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error)
}

type Cache interface {
	Get(ctx context.Context, key string) ([]byte, bool, error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
	Delete(ctx context.Context, key string) error
	Incr(ctx context.Context, key string, window time.Duration) (int64, error)
}

type Publisher interface {
	Publish(ctx context.Context, event OutboxEvent) error
	Close() error
}

type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}
