package s3

import (
	"context"
	"strings"
	"testing"
	"time"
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
