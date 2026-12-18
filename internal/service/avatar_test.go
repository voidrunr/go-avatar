package service

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/voidrunr/go-avatar/internal/domain"
)

type fakeAvatarRepo struct {
	items       map[string]domain.Avatar
	shareTokens map[string]string
}

func newFakeAvatarRepo() *fakeAvatarRepo {
	return &fakeAvatarRepo{items: map[string]domain.Avatar{}, shareTokens: map[string]string{}}
}
func (f *fakeAvatarRepo) CreateAvatar(_ context.Context, a domain.Avatar) error {
	f.items[a.ID] = a
	return nil
}
func (f *fakeAvatarRepo) GetAvatarByID(_ context.Context, id string) (domain.Avatar, error) {
	a, ok := f.items[id]
	if !ok {
		return domain.Avatar{}, domain.ErrNotFound
	}
	return a, nil
}
func (f *fakeAvatarRepo) ListAvatarsByUser(_ context.Context, userID string) ([]domain.Avatar, error) {
	var out []domain.Avatar
	for _, a := range f.items {
		if a.UserID == userID {
			out = append(out, a)
		}
	}
	return out, nil
}
func (f *fakeAvatarRepo) UpdateAvatarStatus(_ context.Context, id string, status domain.AvatarStatus, processedKey string, errMsg string) error {
	a, ok := f.items[id]
	if !ok {
		return domain.ErrNotFound
	}
	a.Status = status
	a.ProcessedKey = processedKey
	a.Error = errMsg
	a.UpdatedAt = time.Now()
	f.items[id] = a
	return nil
}
func (f *fakeAvatarRepo) DeleteAvatar(_ context.Context, id string, userID string) error {
	a, ok := f.items[id]
	if !ok {
		return domain.ErrNotFound
	}
	if a.UserID != userID {
		return domain.ErrForbidden
	}
	delete(f.items, id)
	delete(f.shareTokens, id)
	return nil
}
func (f *fakeAvatarRepo) EnsureAvatarShareToken(_ context.Context, id, userID, newToken string) (string, error) {
	a, ok := f.items[id]
	if !ok {
		return "", domain.ErrNotFound
	}
	if a.UserID != userID {
		return "", domain.ErrForbidden
	}
	if token, ok := f.shareTokens[id]; ok {
		return token, nil
	}
	f.shareTokens[id] = newToken
	return newToken, nil
}
func (f *fakeAvatarRepo) RevokeAvatarShareToken(_ context.Context, id, userID string) error {
	a, ok := f.items[id]
	if !ok {
		return domain.ErrNotFound
	}
	if a.UserID != userID {
		return domain.ErrForbidden
	}
	delete(f.shareTokens, id)
	return nil
}
func (f *fakeAvatarRepo) GetAvatarByShareToken(_ context.Context, token string) (domain.Avatar, error) {
	if token == "" {
		return domain.Avatar{}, domain.ErrNotFound
	}
	for id, shareToken := range f.shareTokens {
		if shareToken == token {
			if a, ok := f.items[id]; ok {
				return a, nil
			}
		}
	}
	return domain.Avatar{}, domain.ErrNotFound
}

type fakeOutbox struct{ events []domain.OutboxEvent }

func (f *fakeOutbox) CreateOutboxEvent(_ context.Context, e domain.OutboxEvent) error {
	f.events = append(f.events, e)
	return nil
}

type fakeStore struct {
	objects map[string][]byte
	types   map[string]string
}

func newFakeStore() *fakeStore {
	return &fakeStore{objects: map[string][]byte{}, types: map[string]string{}}
}
func (s *fakeStore) Put(_ context.Context, key string, contentType string, data []byte) error {
	s.objects[key] = append([]byte(nil), data...)
	if s.types != nil {
		s.types[key] = contentType
	}
	return nil
}
func (s *fakeStore) Get(_ context.Context, key string) ([]byte, string, error) {
	b, ok := s.objects[key]
	if !ok {
		return nil, "", domain.ErrNotFound
	}
	ct := "image/png"
	if s.types != nil && s.types[key] != "" {
		ct = s.types[key]
	}
	return append([]byte(nil), b...), ct, nil
}
func (s *fakeStore) Delete(_ context.Context, key string) error { delete(s.objects, key); return nil }

type fakeCache struct{ data map[string][]byte }

func newFakeCache() *fakeCache { return &fakeCache{data: map[string][]byte{}} }
func (c *fakeCache) Get(_ context.Context, key string) ([]byte, bool, error) {
	b, ok := c.data[key]
	return b, ok, nil
}
func (c *fakeCache) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	c.data[key] = append([]byte(nil), value...)
	return nil
}
func (c *fakeCache) Delete(_ context.Context, key string) error { delete(c.data, key); return nil }

type fakeTx struct{}

func (fakeTx) WithinTx(ctx context.Context, fn func(context.Context) error) error { return fn(ctx) }

func makePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 10, 10))
	for y := 0; y < 10; y++ {
		for x := 0; x < 10; x++ {
			img.Set(x, y, color.RGBA{R: 200, G: 10, B: 10, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAvatarUploadListGetDelete(t *testing.T) {
	repo := newFakeAvatarRepo()
	outbox := &fakeOutbox{}
	store := newFakeStore()
	cache := newFakeCache()
	svc := NewAvatarService(repo, outbox, store, cache, fakeTx{})
	png := makePNG(t)

	av, err := svc.Upload(context.Background(), "u1", "pic.png", "image/png", bytes.NewReader(png), 5<<20)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if av.Status != domain.AvatarStatusPending {
		t.Fatalf("status=%s", av.Status)
	}
	if len(outbox.events) != 1 {
		t.Fatalf("outbox events=%d", len(outbox.events))
	}

	list, err := svc.List(context.Background(), "u1")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("len=%d", len(list))
	}

	got, err := svc.Get(context.Background(), "u1", av.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.ID != av.ID {
		t.Fatalf("id mismatch")
	}

	b, _, err := svc.GetContent(context.Background(), "u1", av.ID)
	if err != nil {
		t.Fatalf("content: %v", err)
	}
	if len(b) == 0 {
		t.Fatal("empty content")
	}

	if err := svc.Delete(context.Background(), "u1", av.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	_, err = svc.Get(context.Background(), "u1", av.ID)
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestAvatarForbidden(t *testing.T) {
	repo := newFakeAvatarRepo()
	svc := NewAvatarService(repo, &fakeOutbox{}, newFakeStore(), newFakeCache(), fakeTx{})
	png := makePNG(t)
	av, err := svc.Upload(context.Background(), "u1", "pic.png", "image/png", bytes.NewReader(png), 5<<20)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	_, err = svc.Get(context.Background(), "u2", av.ID)
	if !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}
}

func TestAvatarInvalidType(t *testing.T) {
	svc := NewAvatarService(newFakeAvatarRepo(), &fakeOutbox{}, newFakeStore(), newFakeCache(), fakeTx{})
	_, err := svc.Upload(context.Background(), "u1", "x.txt", "text/plain", bytes.NewReader([]byte("hello")), 5<<20)
	if !errors.Is(err, domain.ErrUnsupportedMedia) {
		t.Fatalf("expected unsupported, got %v", err)
	}
}

func TestAvatarOriginalContent(t *testing.T) {
	ctx := context.Background()
	repo := newFakeAvatarRepo()
	store := newFakeStore()
	svc := NewAvatarService(repo, &fakeOutbox{}, store, newFakeCache(), fakeTx{})

	original := makePNG(t)
	av, err := svc.Upload(ctx, "u1", "pic.png", "image/png", bytes.NewReader(original), 5<<20)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}

	b, ct, err := svc.GetOriginalContent(ctx, "u1", av.ID)
	if err != nil {
		t.Fatalf("get original: %v", err)
	}
	if !bytes.Equal(b, original) {
		t.Fatal("original bytes mismatch")
	}
	if ct != "image/png" {
		t.Fatalf("content type=%q", ct)
	}

	processed := []byte{0xff, 0xd8, 0xff, 0x00, 0x01}
	if err := store.Put(ctx, "avatars/u1/processed.jpg", "image/jpeg", processed); err != nil {
		t.Fatalf("put processed: %v", err)
	}
	if err := repo.UpdateAvatarStatus(ctx, av.ID, domain.AvatarStatusReady, "avatars/u1/processed.jpg", ""); err != nil {
		t.Fatalf("update status: %v", err)
	}

	content, contentType, err := svc.GetContent(ctx, "u1", av.ID)
	if err != nil {
		t.Fatalf("get content: %v", err)
	}
	if !bytes.Equal(content, processed) {
		t.Fatal("processed content expected")
	}
	if contentType != "image/jpeg" {
		t.Fatalf("processed content type=%q", contentType)
	}

	b, ct, err = svc.GetOriginalContent(ctx, "u1", av.ID)
	if err != nil {
		t.Fatalf("get original after ready: %v", err)
	}
	if !bytes.Equal(b, original) {
		t.Fatal("original bytes changed after ready")
	}
	if ct != "image/png" {
		t.Fatalf("original content type=%q", ct)
	}

	if _, _, err := svc.GetOriginalContent(ctx, "u2", av.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}
}

func TestAvatarShareLifecycle(t *testing.T) {
	ctx := context.Background()
	repo := newFakeAvatarRepo()
	store := newFakeStore()
	svc := NewAvatarService(repo, &fakeOutbox{}, store, newFakeCache(), fakeTx{})

	av, err := svc.Upload(ctx, "u1", "pic.png", "image/png", bytes.NewReader(makePNG(t)), 5<<20)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if _, err := svc.Share(ctx, "u1", av.ID); !errors.Is(err, domain.ErrAvatarNotReady) {
		t.Fatalf("expected not ready, got %v", err)
	}
	if _, err := svc.Share(ctx, "u2", av.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}
	if _, _, err := svc.GetSharedContent(ctx, ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected not found for empty token, got %v", err)
	}

	const processedKey = "avatars/u1/processed.jpg"
	processed := []byte("processed-jpeg-bytes")
	if err := store.Put(ctx, processedKey, "image/jpeg", processed); err != nil {
		t.Fatalf("put processed: %v", err)
	}
	if err := repo.UpdateAvatarStatus(ctx, av.ID, domain.AvatarStatusReady, processedKey, ""); err != nil {
		t.Fatalf("update status: %v", err)
	}

	first, err := svc.Share(ctx, "u1", av.ID)
	if err != nil {
		t.Fatalf("share: %v", err)
	}
	if !strings.HasPrefix(first, sharePathPrefix) {
		t.Fatalf("share path=%q", first)
	}
	token := strings.TrimPrefix(first, sharePathPrefix)
	if len(token) != 43 {
		t.Fatalf("token length=%d", len(token))
	}
	second, err := svc.Share(ctx, "u1", av.ID)
	if err != nil {
		t.Fatalf("share again: %v", err)
	}
	if second != first {
		t.Fatalf("share not idempotent: %q != %q", first, second)
	}

	b, ct, err := svc.GetSharedContent(ctx, token)
	if err != nil {
		t.Fatalf("shared content: %v", err)
	}
	if !bytes.Equal(b, processed) {
		t.Fatalf("unexpected shared bytes: %q", b)
	}
	if ct != "image/jpeg" {
		t.Fatalf("content type=%q", ct)
	}
	if _, _, err := svc.GetSharedContent(ctx, "unknown"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected not found for unknown token, got %v", err)
	}

	if err := svc.RevokeShare(ctx, "u2", av.ID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected forbidden revoke, got %v", err)
	}
	if err := svc.RevokeShare(ctx, "u1", av.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, _, err := svc.GetSharedContent(ctx, token); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected revoked token not found, got %v", err)
	}

	third, err := svc.Share(ctx, "u1", av.ID)
	if err != nil {
		t.Fatalf("reshare: %v", err)
	}
	if third == first {
		t.Fatalf("expected a new token after revoke")
	}
	newToken := strings.TrimPrefix(third, sharePathPrefix)
	if err := svc.Delete(ctx, "u1", av.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, _, err := svc.GetSharedContent(ctx, newToken); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected deleted avatar token not found, got %v", err)
	}
}
