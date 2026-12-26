package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
)

func TestSetupTracesWithoutEndpoint(t *testing.T) {
	t.Parallel()
	shutdown, err := SetupTraces(context.Background(), Config{ServiceName: "go-avatar-test"})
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

func TestSignalEndpoint(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		endpoint string
		want     string
	}{
		{name: "plain", endpoint: "http://collector:4318", want: "http://collector:4318/v1/traces"},
		{name: "trailing slash", endpoint: "http://collector:4318/", want: "http://collector:4318/v1/traces"},
		{name: "existing path", endpoint: "http://collector:4318/custom", want: "http://collector:4318/custom"},
		{name: "invalid url", endpoint: "http://[::1", want: "http://[::1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := signalEndpoint(tt.endpoint, "/v1/traces"); got != tt.want {
				t.Fatalf("got=%s want=%s", got, tt.want)
			}
		})
	}
}

func TestSetupTracesWithEndpoint(t *testing.T) {
	previousProvider := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(previousProvider) })

	shutdown, err := SetupTraces(context.Background(), Config{
		Endpoint:       "http://127.0.0.1:4318",
		Insecure:       true,
		ServiceName:    "go-avatar-test",
		ServiceVersion: "1.2.3",
		Environment:    "test",
	})
	if err != nil {
		t.Fatalf("setup traces: %v", err)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}
