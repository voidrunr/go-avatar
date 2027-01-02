package s3

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/voidrunr/go-avatar/internal/domain"
	"github.com/voidrunr/go-avatar/internal/resilience"
)

func TestNew(t *testing.T) {
	t.Parallel()
	store, err := New("http://localhost:9000", "access", "secret", "avatars", "us-east-1", false, "http://localhost:9000")
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if store.bucket != "avatars" || store.publicEndpoint != "http://localhost:9000" {
		t.Fatalf("store=%+v", store)
	}

	store, err = New("minio:9000", "access", "secret", "avatars", "us-east-1", false, "")
	if err != nil {
		t.Fatalf("new host only: %v", err)
	}
	if store.client == nil {
		t.Fatal("client is nil")
	}
}

func TestNewRejectsInvalidEndpoint(t *testing.T) {
	t.Parallel()
	if _, err := New("://bad", "access", "secret", "avatars", "us-east-1", false, ""); err == nil {
		t.Fatal("expected endpoint error")
	}
}

func TestPresignGet(t *testing.T) {
	t.Parallel()
	store, err := New("http://localhost:9000", "access", "secret", "avatars", "us-east-1", false, "")
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	url, err := store.PresignGet(context.Background(), "avatars/u1/a1/original.png", time.Minute)
	if err != nil {
		t.Fatalf("presign: %v", err)
	}
	if !strings.Contains(url, "X-Amz-Signature") {
		t.Fatalf("url=%q", url)
	}
}

func TestUsage(t *testing.T) {
	t.Parallel()
	store := &Storage{
		bucket: "avatars",
		listObjects: func(_ context.Context, bucket string, opts minio.ListObjectsOptions) <-chan minio.ObjectInfo {
			if bucket != "avatars" || !opts.Recursive {
				t.Errorf("bucket=%q recursive=%v", bucket, opts.Recursive)
			}
			ch := make(chan minio.ObjectInfo, 3)
			ch <- minio.ObjectInfo{Key: "a", Size: 10}
			ch <- minio.ObjectInfo{Key: "b", Size: 32}
			ch <- minio.ObjectInfo{Key: "c", Size: 8}
			close(ch)
			return ch
		},
	}
	got, err := store.Usage(context.Background())
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if got != 50 {
		t.Fatalf("usage=%d want=50", got)
	}
}

func TestUsageListError(t *testing.T) {
	t.Parallel()
	store := &Storage{
		bucket: "avatars",
		listObjects: func(context.Context, string, minio.ListObjectsOptions) <-chan minio.ObjectInfo {
			ch := make(chan minio.ObjectInfo, 1)
			ch <- minio.ObjectInfo{Err: errors.New("list failed")}
			close(ch)
			return ch
		},
	}
	if _, err := store.Usage(context.Background()); err == nil || !strings.Contains(err.Error(), "list failed") {
		t.Fatalf("err=%v", err)
	}
}

func TestUsageRequiresLister(t *testing.T) {
	t.Parallel()
	if _, err := (&Storage{}).Usage(context.Background()); err == nil {
		t.Fatal("expected error")
	}
}

func TestRecordCancellationReleasesHalfOpenSlot(t *testing.T) {
	now := time.Unix(1000, 0)
	breaker := resilience.New(resilience.Config{
		MaxFailures: 1,
		OpenTimeout: time.Second,
		Now:         func() time.Time { return now },
	})
	store := &Storage{breaker: breaker}
	permit, err := breaker.Allow()
	if err != nil {
		t.Fatalf("allow: %v", err)
	}
	store.record(context.Background(), permit, errors.New("s3 down"))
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
	store.record(canceled, permit, context.Canceled)
	if breaker.State() != resilience.StateHalfOpen {
		t.Fatalf("state=%v", breaker.State())
	}
	permit, err = breaker.Allow()
	if err != nil {
		t.Fatalf("allow after cancel: %v", err)
	}
	store.record(context.Background(), permit, domain.ErrNotFound)
	if breaker.State() != resilience.StateClosed {
		t.Fatalf("state=%v", breaker.State())
	}
}
