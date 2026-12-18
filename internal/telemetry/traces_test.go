package telemetry

import (
	"context"
	"testing"
)

func TestSetupTracesWithoutEndpoint(t *testing.T) {
	t.Parallel()
	shutdown, err := SetupTraces(context.Background(), TraceConfig{ServiceName: "go-avatar-test"})
	if err != nil {
		t.Fatalf("setup traces: %v", err)
	}
	if shutdown == nil {
		t.Fatal("nil shutdown")
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}
