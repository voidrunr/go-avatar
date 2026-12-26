package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/voidrunr/go-avatar/internal/domain"
	"github.com/voidrunr/go-avatar/internal/telemetry"
)

type fakeProcessedEvents struct {
	seen    map[string]bool
	isErr   error
	markErr error
}

func (f *fakeProcessedEvents) IsProcessedEvent(_ context.Context, eventID string) (bool, error) {
	if f.isErr != nil {
		return false, f.isErr
	}
	return f.seen[eventID], nil
}

func (f *fakeProcessedEvents) MarkProcessedEvent(_ context.Context, eventID string) (bool, error) {
	if f.markErr != nil {
		return false, f.markErr
	}
	if f.seen[eventID] {
		return false, nil
	}
	f.seen[eventID] = true
	return true, nil
}

type fakeWorkerAvatarRepo struct {
	statuses     []domain.AvatarStatus
	processedKey string
	errMsg       string
	calls        int
	err          error
	failOnCall   int
}

func (f *fakeWorkerAvatarRepo) UpdateAvatarStatus(_ context.Context, _ string, status domain.AvatarStatus, processedKey, errMsg string) error {
	f.calls++
	if f.err != nil && (f.failOnCall == 0 || f.calls == f.failOnCall) {
		return f.err
	}
	f.statuses = append(f.statuses, status)
	f.processedKey = processedKey
	f.errMsg = errMsg
	return nil
}

type fakeWorkerStore struct {
	objects    map[string][]byte
	getErr     error
	getErrOnce error
	getCalls   int
	putErr     error
}

func (f *fakeWorkerStore) Get(_ context.Context, key string) ([]byte, string, error) {
	f.getCalls++
	if f.getCalls == 1 && f.getErrOnce != nil {
		return nil, "", f.getErrOnce
	}
	if f.getErr != nil {
		return nil, "", f.getErr
	}
	b, ok := f.objects[key]
	if !ok {
		return nil, "", domain.ErrNotFound
	}
	return append([]byte(nil), b...), "image/png", nil
}

func (f *fakeWorkerStore) Put(_ context.Context, key, ct string, data []byte) error {
	if f.putErr != nil {
		return f.putErr
	}
	f.objects[key] = append([]byte(nil), data...)
	return nil
}

func workerLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func uploadPayload(t *testing.T, eventID, avatarID, userID, key string) []byte {
	t.Helper()
	b, err := json.Marshal(domain.AvatarUploadedPayload{
		EventID:     eventID,
		AvatarID:    avatarID,
		UserID:      userID,
		OriginalKey: key,
		ContentType: "image/png",
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestWorkerHandleProcessesAvatar(t *testing.T) {
	t.Parallel()
	repo := &fakeWorkerAvatarRepo{}
	processed := &fakeProcessedEvents{seen: map[string]bool{}}
	store := &fakeWorkerStore{objects: map[string][]byte{"avatars/u1/a1/original.png": makePNG(t)}}
	worker := NewWorker(repo, processed, store, workerLogger(), telemetry.NewMetrics())

	if err := worker.Handle(context.Background(), uploadPayload(t, "e1", "a1", "u1", "avatars/u1/a1/original.png")); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if len(repo.statuses) != 2 || repo.statuses[0] != domain.AvatarStatusProcessing || repo.statuses[1] != domain.AvatarStatusReady {
		t.Fatalf("statuses=%v", repo.statuses)
	}
	if !processed.seen["e1"] {
		t.Fatal("event not marked processed")
	}
	if _, ok := store.objects["avatars/u1/a1/processed.jpg"]; !ok {
		t.Fatal("processed object not stored")
	}
	if repo.processedKey != "avatars/u1/a1/processed.jpg" {
		t.Fatalf("processed key=%s", repo.processedKey)
	}
}

func TestWorkerHandleSkipsDuplicate(t *testing.T) {
	t.Parallel()
	repo := &fakeWorkerAvatarRepo{}
	processed := &fakeProcessedEvents{seen: map[string]bool{"e1": true}}
	store := &fakeWorkerStore{objects: map[string][]byte{"avatars/u1/a1/original.png": makePNG(t)}}
	worker := NewWorker(repo, processed, store, workerLogger(), telemetry.NewMetrics())

	if err := worker.Handle(context.Background(), uploadPayload(t, "e1", "a1", "u1", "avatars/u1/a1/original.png")); err != nil {
		t.Fatalf("handle: %v", err)
	}
	if len(repo.statuses) != 0 {
		t.Fatalf("statuses=%v", repo.statuses)
	}
}

func TestWorkerHandleInvalidPayload(t *testing.T) {
	t.Parallel()
	worker := NewWorker(&fakeWorkerAvatarRepo{}, &fakeProcessedEvents{seen: map[string]bool{}}, &fakeWorkerStore{}, workerLogger(), telemetry.NewMetrics())

	if err := worker.Handle(context.Background(), []byte("{")); err == nil {
		t.Fatal("expected decode error")
	}
	if err := worker.Handle(context.Background(), []byte(`{"event_id":"e1"}`)); err == nil {
		t.Fatal("expected invalid payload error")
	}
}

func TestWorkerHandleDoesNotMarkTransientFailure(t *testing.T) {
	t.Parallel()
	repo := &fakeWorkerAvatarRepo{}
	processed := &fakeProcessedEvents{seen: map[string]bool{}}
	store := &fakeWorkerStore{objects: map[string][]byte{}, getErr: errors.New("storage down")}
	worker := NewWorker(repo, processed, store, workerLogger(), telemetry.NewMetrics())

	err := worker.Handle(context.Background(), uploadPayload(t, "e1", "a1", "u1", "avatars/u1/a1/original.png"))
	if err == nil {
		t.Fatal("expected error")
	}
	if errors.Is(err, domain.ErrPermanent) {
		t.Fatalf("transient error marked permanent: %v", err)
	}
	if len(repo.statuses) != 1 || repo.statuses[0] != domain.AvatarStatusProcessing {
		t.Fatalf("statuses=%v", repo.statuses)
	}
	if processed.seen["e1"] {
		t.Fatal("event marked processed after failure")
	}
}

func TestWorkerHandleMarksPermanentFailure(t *testing.T) {
	t.Parallel()
	repo := &fakeWorkerAvatarRepo{}
	processed := &fakeProcessedEvents{seen: map[string]bool{}}
	store := &fakeWorkerStore{objects: map[string][]byte{}, getErr: domain.ErrNotFound}
	worker := NewWorker(repo, processed, store, workerLogger(), telemetry.NewMetrics())

	err := worker.Handle(context.Background(), uploadPayload(t, "e1", "a1", "u1", "avatars/u1/a1/original.png"))
	if !errors.Is(err, domain.ErrPermanent) {
		t.Fatalf("expected permanent error, got %v", err)
	}
	if len(repo.statuses) != 2 || repo.statuses[1] != domain.AvatarStatusFailed {
		t.Fatalf("statuses=%v", repo.statuses)
	}
	if processed.seen["e1"] {
		t.Fatal("event marked processed after failure")
	}
}

func TestProcessAvatarResizesLargeImage(t *testing.T) {
	t.Parallel()
	img := image.NewRGBA(image.Rect(0, 0, 800, 600))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}

	data, ct, ext, err := ProcessAvatar(buf.Bytes(), "image/png")
	if err != nil {
		t.Fatal(err)
	}
	if ct != "image/jpeg" || ext != ".jpg" {
		t.Fatalf("ct=%s ext=%s", ct, ext)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 256 || cfg.Height != 192 {
		t.Fatalf("size=%dx%d", cfg.Width, cfg.Height)
	}
}

func TestHandleWithRetryStopsOnContextCancel(t *testing.T) {
	t.Parallel()
	worker := NewWorker(&fakeWorkerAvatarRepo{}, &fakeProcessedEvents{seen: map[string]bool{}}, &fakeWorkerStore{}, workerLogger(), telemetry.NewMetrics())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	err := worker.HandleWithRetry(ctx, []byte("{"), 3)
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestHandleWithRetryDoesNotRetryPermanent(t *testing.T) {
	t.Parallel()
	repo := &fakeWorkerAvatarRepo{}
	processed := &fakeProcessedEvents{seen: map[string]bool{}}
	store := &fakeWorkerStore{objects: map[string][]byte{}}
	worker := NewWorker(repo, processed, store, workerLogger(), telemetry.NewMetrics())

	err := worker.HandleWithRetry(context.Background(), []byte("{"), 3)
	if !errors.Is(err, domain.ErrPermanent) {
		t.Fatalf("expected permanent error, got %v", err)
	}
	if len(repo.statuses) != 0 {
		t.Fatalf("unexpected status updates: %v", repo.statuses)
	}
}

func TestHandleWithRetryRecordsFinalOutcomeOnce(t *testing.T) {
	t.Parallel()
	repo := &fakeWorkerAvatarRepo{}
	processed := &fakeProcessedEvents{seen: map[string]bool{}}
	store := &fakeWorkerStore{
		objects:    map[string][]byte{"avatars/u1/a1/original.png": makePNG(t)},
		getErrOnce: errors.New("transient storage error"),
	}
	metrics := telemetry.NewMetrics()
	worker := NewWorker(repo, processed, store, workerLogger(), metrics)

	if err := worker.HandleWithRetry(context.Background(), uploadPayload(t, "e1", "a1", "u1", "avatars/u1/a1/original.png"), 3); err != nil {
		t.Fatalf("handle with retry: %v", err)
	}
	if store.getCalls != 2 {
		t.Fatalf("get calls=%d", store.getCalls)
	}
	if got := testutil.ToFloat64(metrics.AvatarProcessing.WithLabelValues("success")); got != 1 {
		t.Fatalf("success count=%v", got)
	}
	if got := testutil.ToFloat64(metrics.AvatarProcessing.WithLabelValues("error")); got != 0 {
		t.Fatalf("error count=%v", got)
	}
}

func TestWorkerHandleErrorPaths(t *testing.T) {
	t.Parallel()
	validKey := "avatars/u1/a1/original.png"
	tests := []struct {
		name      string
		setup     func(*fakeWorkerAvatarRepo, *fakeProcessedEvents, *fakeWorkerStore)
		wantErr   string
		permanent bool
	}{
		{
			name: "check processed",
			setup: func(_ *fakeWorkerAvatarRepo, processed *fakeProcessedEvents, _ *fakeWorkerStore) {
				processed.isErr = errors.New("database down")
			},
			wantErr: "check processed",
		},
		{
			name: "set processing",
			setup: func(repo *fakeWorkerAvatarRepo, _ *fakeProcessedEvents, _ *fakeWorkerStore) {
				repo.err = errors.New("database down")
			},
			wantErr: "set processing",
		},
		{
			name: "process image",
			setup: func(_ *fakeWorkerAvatarRepo, _ *fakeProcessedEvents, store *fakeWorkerStore) {
				store.objects[validKey] = []byte("not an image")
			},
			wantErr:   "process avatar",
			permanent: true,
		},
		{
			name: "put processed",
			setup: func(_ *fakeWorkerAvatarRepo, _ *fakeProcessedEvents, store *fakeWorkerStore) {
				store.objects[validKey] = makePNG(t)
				store.putErr = errors.New("storage down")
			},
			wantErr: "put processed",
		},
		{
			name: "set ready",
			setup: func(repo *fakeWorkerAvatarRepo, _ *fakeProcessedEvents, store *fakeWorkerStore) {
				store.objects[validKey] = makePNG(t)
				repo.err = errors.New("database down")
				repo.failOnCall = 2
			},
			wantErr: "set ready",
		},
		{
			name: "mark processed",
			setup: func(_ *fakeWorkerAvatarRepo, processed *fakeProcessedEvents, store *fakeWorkerStore) {
				store.objects[validKey] = makePNG(t)
				processed.markErr = errors.New("database down")
			},
			wantErr: "mark processed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			repo := &fakeWorkerAvatarRepo{}
			processed := &fakeProcessedEvents{seen: map[string]bool{}}
			store := &fakeWorkerStore{objects: map[string][]byte{}}
			tt.setup(repo, processed, store)
			worker := NewWorker(repo, processed, store, workerLogger(), telemetry.NewMetrics())

			err := worker.Handle(context.Background(), uploadPayload(t, "e1", "a1", "u1", validKey))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err=%v want substring %q", err, tt.wantErr)
			}
			if got := errors.Is(err, domain.ErrPermanent); got != tt.permanent {
				t.Fatalf("permanent=%v want=%v err=%v", got, tt.permanent, err)
			}
		})
	}
}

func TestHandleWithRetryDefaultsToSingleAttempt(t *testing.T) {
	t.Parallel()
	store := &fakeWorkerStore{objects: map[string][]byte{}, getErr: errors.New("storage down")}
	metrics := telemetry.NewMetrics()
	worker := NewWorker(&fakeWorkerAvatarRepo{}, &fakeProcessedEvents{seen: map[string]bool{}}, store, workerLogger(), metrics)

	err := worker.HandleWithRetry(context.Background(), uploadPayload(t, "e1", "a1", "u1", "avatars/u1/a1/original.png"), 0)
	if err == nil {
		t.Fatal("expected error")
	}
	if store.getCalls != 1 {
		t.Fatalf("get calls=%d", store.getCalls)
	}
	if got := testutil.ToFloat64(metrics.AvatarProcessing.WithLabelValues("error")); got != 1 {
		t.Fatalf("error count=%v", got)
	}
}

func TestHandleWithRetryStopsWhenContextCanceledDuringBackoff(t *testing.T) {
	t.Parallel()
	store := &fakeWorkerStore{objects: map[string][]byte{}, getErr: errors.New("storage down")}
	worker := NewWorker(&fakeWorkerAvatarRepo{}, &fakeProcessedEvents{seen: map[string]bool{}}, store, workerLogger(), telemetry.NewMetrics())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	err := worker.HandleWithRetry(ctx, uploadPayload(t, "e1", "a1", "u1", "avatars/u1/a1/original.png"), 3)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v", err)
	}
}
