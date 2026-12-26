package telemetry

import (
	"context"
	"testing"
)

func TestSetupLogsWithoutEndpoint(t *testing.T) {
	t.Parallel()
	handler, shutdown, err := SetupLogs(context.Background(), Config{})
	if err != nil {
		t.Fatalf("setup logs: %v", err)
	}
	if handler != nil {
		t.Fatal("expected nil handler without endpoint")
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestSetupLogsWithEndpoint(t *testing.T) {
	handler, shutdown, err := SetupLogs(context.Background(), Config{
		Endpoint:       "http://127.0.0.1:4318",
		Insecure:       true,
		ServiceName:    "go-avatar-test",
		ServiceVersion: "1.2.3",
		Environment:    "test",
	})
	if err != nil {
		t.Fatalf("setup logs: %v", err)
	}
	if handler == nil {
		t.Fatal("nil handler")
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}
