package rabbitmq

import (
	"log/slog"
	"testing"
)

func TestNewPublisherRejectsInvalidURL(t *testing.T) {
	t.Parallel()
	if _, err := NewPublisher("://bad", "avatars"); err == nil {
		t.Fatal("expected dial error")
	}
}

func TestNewConsumerRejectsInvalidURL(t *testing.T) {
	t.Parallel()
	if _, err := NewConsumer("://bad", "avatars", slog.Default()); err == nil {
		t.Fatal("expected dial error")
	}
}

func TestCloseNilConnections(t *testing.T) {
	t.Parallel()
	if err := (&Publisher{}).Close(); err != nil {
		t.Fatalf("publisher close: %v", err)
	}
	if err := (&Consumer{}).Close(); err != nil {
		t.Fatalf("consumer close: %v", err)
	}
}
