package telemetry

import (
	"testing"
)

func TestNewResourceUsesConfiguredServiceVersion(t *testing.T) {
	res := newResource(Config{
		ServiceName:    "go-avatar-test",
		ServiceVersion: "1.2.3",
		Environment:    "test",
	})
	attrs := make(map[string]string)
	for _, kv := range res.Attributes() {
		attrs[string(kv.Key)] = kv.Value.AsString()
	}
	if attrs["service.name"] != "go-avatar-test" {
		t.Fatalf("service.name=%q", attrs["service.name"])
	}
	if attrs["service.version"] != "1.2.3" {
		t.Fatalf("service.version=%q", attrs["service.version"])
	}
	if attrs["deployment.environment.name"] != "test" {
		t.Fatalf("deployment.environment.name=%q", attrs["deployment.environment.name"])
	}
	if res.SchemaURL() != "https://opentelemetry.io/schemas/1.37.0" {
		t.Fatalf("schema=%q", res.SchemaURL())
	}
}

func TestNewResourceDefaults(t *testing.T) {
	res := newResource(Config{})
	attrs := make(map[string]string)
	for _, kv := range res.Attributes() {
		attrs[string(kv.Key)] = kv.Value.AsString()
	}
	if attrs["service.name"] != "go-avatar" {
		t.Fatalf("service.name=%q", attrs["service.name"])
	}
	if attrs["service.version"] != "dev" {
		t.Fatalf("service.version=%q", attrs["service.version"])
	}
}
