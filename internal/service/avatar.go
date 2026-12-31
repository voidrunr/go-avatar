package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/voidrunr/go-avatar/internal/domain"
	"github.com/voidrunr/go-avatar/internal/telemetry"
)

type AvatarRepo interface {
	CreateAvatar(ctx context.Context, a domain.Avatar) error
	GetAvatarByID(ctx context.Context, id string) (domain.Avatar, error)
	ListAvatarsByUser(ctx context.Context, userID string) ([]domain.Avatar, error)
	UpdateAvatarStatus(ctx context.Context, id string, status domain.AvatarStatus, processedKey string, errMsg string) error
	DeleteAvatar(ctx context.Context, id string, userID string) error
	EnsureAvatarShareToken(ctx context.Context, id, userID, newToken string) (string, error)
	RevokeAvatarShareToken(ctx context.Context, id, userID string) error
	GetAvatarByShareToken(ctx context.Context, token string) (domain.Avatar, error)
}

type OutboxRepo interface {
	CreateOutboxEvent(ctx context.Context, e domain.OutboxEvent) error
}

type Storage interface {
	Put(ctx context.Context, key string, contentType string, data []byte) error
	Get(ctx context.Context, key string) ([]byte, string, error)
	Delete(ctx context.Context, key string) error
}

type Cache interface {
	Get(ctx context.Context, key string) ([]byte, bool, error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
	Delete(ctx context.Context, key string) error
}

type Transactor interface {
	WithinTx(ctx context.Context, fn func(ctx context.Context) error) error
}

type AvatarService struct {
	avatars AvatarRepo
	outbox  OutboxRepo
	store   Storage
	cache   Cache
	tx      Transactor
}

func NewAvatarService(avatars AvatarRepo, outbox OutboxRepo, store Storage, cache Cache, tx Transactor) *AvatarService {
	return &AvatarService{avatars: avatars, outbox: outbox, store: store, cache: cache, tx: tx}
}

func (s *AvatarService) Upload(ctx context.Context, userID, filename, contentType string, r io.Reader, maxBytes int64) (domain.Avatar, error) {
	if userID == "" {
		return domain.Avatar{}, domain.ErrUnauthorized
	}
	filename = strings.TrimSpace(path.Base(filename))
	if filename == "." || filename == "/" || filename == "" {
		filename = "avatar"
	}
	ct := normalizeContentType(contentType, filename)
	if !isAllowedContentType(ct) {
		return domain.Avatar{}, domain.ErrUnsupportedMedia
	}
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return domain.Avatar{}, fmt.Errorf("read upload: %w", err)
	}
	if len(data) == 0 || int64(len(data)) > maxBytes {
		return domain.Avatar{}, domain.ErrInvalidInput
	}
	// Validate image decodable.
	if _, _, err := image.DecodeConfig(bytes.NewReader(data)); err != nil {
		return domain.Avatar{}, domain.ErrInvalidInput
	}

	now := time.Now().UTC()
	avatarID := uuid.NewString()
	eventID := uuid.NewString()
	originalKey := fmt.Sprintf("avatars/%s/%s/original%s", userID, avatarID, extForContentType(ct))
	avatar := domain.Avatar{
		ID:           avatarID,
		UserID:       userID,
		Status:       domain.AvatarStatusPending,
		OriginalName: filename,
		ContentType:  ct,
		Size:         int64(len(data)),
		OriginalKey:  originalKey,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	payload, err := json.Marshal(domain.AvatarUploadedPayload{
		EventID:     eventID,
		AvatarID:    avatarID,
		UserID:      userID,
		OriginalKey: originalKey,
		ContentType: ct,
	})
	if err != nil {
		return domain.Avatar{}, err
	}
	outboxEvent := domain.OutboxEvent{
		ID:          uuid.NewString(),
		EventID:     eventID,
		AggregateID: avatarID,
		EventType:   "avatar.uploaded",
		Payload:     payload,
		TraceParent: telemetry.InjectTraceParent(ctx),
		Status:      "pending",
		AvailableAt: now,
		CreatedAt:   now,
	}

	if err := s.store.Put(ctx, originalKey, ct, data); err != nil {
		return domain.Avatar{}, fmt.Errorf("put original: %w", err)
	}

	err = s.tx.WithinTx(ctx, func(ctx context.Context) error {
		if err := s.avatars.CreateAvatar(ctx, avatar); err != nil {
			return err
		}
		if err := s.outbox.CreateOutboxEvent(ctx, outboxEvent); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		_ = s.store.Delete(context.Background(), originalKey)
		return domain.Avatar{}, err
	}
	_ = s.cache.Delete(ctx, "avatars:list:"+userID)
	return avatar, nil
}

func (s *AvatarService) List(ctx context.Context, userID string) ([]domain.Avatar, error) {
	if userID == "" {
		return nil, domain.ErrUnauthorized
	}
	key := "avatars:list:" + userID
	if b, ok, err := s.cache.Get(ctx, key); err == nil && ok {
		var cached []domain.Avatar
		if json.Unmarshal(b, &cached) == nil {
			return cached, nil
		}
	}
	list, err := s.avatars.ListAvatarsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []domain.Avatar{}
	}
	if b, err := json.Marshal(list); err == nil {
		_ = s.cache.Set(ctx, key, b, 30*time.Second)
	}
	return list, nil
}

func (s *AvatarService) Get(ctx context.Context, userID, avatarID string) (domain.Avatar, error) {
	a, err := s.avatars.GetAvatarByID(ctx, avatarID)
	if err != nil {
		return domain.Avatar{}, err
	}
	if a.UserID != userID {
		return domain.Avatar{}, domain.ErrForbidden
	}
	return a, nil
}

func (s *AvatarService) GetContent(ctx context.Context, userID, avatarID string) ([]byte, string, error) {
	a, err := s.Get(ctx, userID, avatarID)
	if err != nil {
		return nil, "", err
	}
	key := a.OriginalKey
	if a.ProcessedKey != "" {
		key = a.ProcessedKey
	}
	b, ct, err := s.store.Get(ctx, key)
	if err != nil {
		return nil, "", err
	}
	if ct == "" {
		ct = a.ContentType
	}
	return b, ct, nil
}

func (s *AvatarService) GetOriginalContent(ctx context.Context, userID, avatarID string) ([]byte, string, error) {
	a, err := s.Get(ctx, userID, avatarID)
	if err != nil {
		return nil, "", err
	}
	if a.OriginalKey == "" {
		return nil, "", domain.ErrNotFound
	}
	b, ct, err := s.store.Get(ctx, a.OriginalKey)
	if err != nil {
		return nil, "", err
	}
	if ct == "" {
		ct = a.ContentType
	}
	return b, ct, nil
}

const sharePathPrefix = "/api/share/avatars/"

func generateShareToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate share token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func (s *AvatarService) Share(ctx context.Context, userID, avatarID string) (string, error) {
	if userID == "" {
		return "", domain.ErrUnauthorized
	}
	a, err := s.Get(ctx, userID, avatarID)
	if err != nil {
		return "", err
	}
	if a.Status != domain.AvatarStatusReady || a.ProcessedKey == "" {
		return "", domain.ErrAvatarNotReady
	}
	token, err := generateShareToken()
	if err != nil {
		return "", err
	}
	saved, err := s.avatars.EnsureAvatarShareToken(ctx, avatarID, userID, token)
	if err != nil {
		return "", err
	}
	return sharePathPrefix + saved, nil
}

func (s *AvatarService) RevokeShare(ctx context.Context, userID, avatarID string) error {
	if userID == "" {
		return domain.ErrUnauthorized
	}
	if _, err := s.Get(ctx, userID, avatarID); err != nil {
		return err
	}
	return s.avatars.RevokeAvatarShareToken(ctx, avatarID, userID)
}

func (s *AvatarService) GetSharedContent(ctx context.Context, token string) ([]byte, string, error) {
	if token == "" {
		return nil, "", domain.ErrNotFound
	}
	a, err := s.avatars.GetAvatarByShareToken(ctx, token)
	if err != nil {
		return nil, "", err
	}
	if a.Status != domain.AvatarStatusReady || a.ProcessedKey == "" {
		return nil, "", domain.ErrNotFound
	}
	b, ct, err := s.store.Get(ctx, a.ProcessedKey)
	if err != nil {
		return nil, "", err
	}
	if ct == "" {
		ct = "image/jpeg"
	}
	return b, ct, nil
}

func (s *AvatarService) Delete(ctx context.Context, userID, avatarID string) error {
	a, err := s.Get(ctx, userID, avatarID)
	if err != nil {
		return err
	}
	if err := s.avatars.DeleteAvatar(ctx, avatarID, userID); err != nil {
		return err
	}
	_ = s.store.Delete(ctx, a.OriginalKey)
	if a.ProcessedKey != "" {
		_ = s.store.Delete(ctx, a.ProcessedKey)
	}
	_ = s.cache.Delete(ctx, "avatars:list:"+userID)
	return nil
}

func normalizeContentType(contentType, filename string) string {
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	switch ct {
	case "image/jpeg", "image/png", "image/gif":
		return ct
	}
	switch strings.ToLower(path.Ext(filename)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	default:
		return ct
	}
}

func isAllowedContentType(ct string) bool {
	switch ct {
	case "image/jpeg", "image/png", "image/gif":
		return true
	default:
		return false
	}
}

func extForContentType(ct string) string {
	switch ct {
	case "image/png":
		return ".png"
	case "image/gif":
		return ".gif"
	default:
		return ".jpg"
	}
}

// ProcessAvatar transforms an original image and returns processed bytes/content type/key suffix.
func ProcessAvatar(data []byte, contentType string) ([]byte, string, string, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", "", fmt.Errorf("decode image: %w", err)
	}
	thumb := resizeThumbnail(img, 256)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, thumb, &jpeg.Options{Quality: 85}); err != nil {
		return nil, "", "", fmt.Errorf("encode jpeg: %w", err)
	}
	return buf.Bytes(), "image/jpeg", ".jpg", nil
}

func resizeThumbnail(src image.Image, maxSide int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return src
	}
	if w <= maxSide && h <= maxSide {
		return src
	}
	var newW, newH int
	if w >= h {
		newW = maxSide
		newH = h * maxSide / w
	} else {
		newH = maxSide
		newW = w * maxSide / h
	}
	if newW < 1 {
		newW = 1
	}
	if newH < 1 {
		newH = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
	for y := 0; y < newH; y++ {
		sy := b.Min.Y + y*h/newH
		for x := 0; x < newW; x++ {
			sx := b.Min.X + x*w/newW
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	return dst
}
