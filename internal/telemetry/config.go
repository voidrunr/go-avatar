package telemetry

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	sdkresource "go.opentelemetry.io/otel/sdk/resource"
)

type Config struct {
	Endpoint       string
	Insecure       bool
	ServiceName    string
	ServiceVersion string
	Environment    string
}

type Shutdown func(context.Context) error

func resolveServiceName(serviceName string) string {
	if serviceName != "" {
		return serviceName
	}
	return "go-avatar"
}

func resolveServiceVersion(version string) string {
	if version != "" {
		return version
	}
	return "dev"
}

func newResource(cfg Config) *sdkresource.Resource {
	return sdkresource.NewWithAttributes(
		"",
		attribute.String("service.name", resolveServiceName(cfg.ServiceName)),
		attribute.String("service.version", resolveServiceVersion(cfg.ServiceVersion)),
		attribute.String("deployment.environment", cfg.Environment),
	)
}
