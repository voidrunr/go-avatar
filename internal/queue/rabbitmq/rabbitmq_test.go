package rabbitmq

import (
	"log/slog"
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
)

func TestNewPublisherRejectsInvalidURL(t *testing.T) {
	t.Parallel()
	if _, err := NewPublisher("://bad", "avatars"); err == nil {
		t.Fatal("expected dial error")
	}
}

func TestNewConsumerDoesNotDial(t *testing.T) {
	t.Parallel()
	if c := NewConsumer("://bad", "avatars", slog.Default()); c == nil {
		t.Fatal("nil consumer")
	}
}

func TestCloseNilPublisher(t *testing.T) {
	t.Parallel()
	if err := (&Publisher{}).Close(); err != nil {
		t.Fatalf("publisher close: %v", err)
	}
}

func TestRetryCount(t *testing.T) {
	t.Parallel()
	if got := retryCount(amqp.Table{"x-retry-count": int32(2)}); got != 2 {
		t.Fatalf("got=%d", got)
	}
	if got := retryCount(amqp.Table{"x-retry-count": int64(3)}); got != 3 {
		t.Fatalf("got=%d", got)
	}
	if got := retryCount(nil); got != 0 {
		t.Fatalf("got=%d", got)
	}
}
