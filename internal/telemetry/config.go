package telemetry

import (
	"context"

	sdkresource "go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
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
		semconv.SchemaURL,
		semconv.ServiceName(resolveServiceName(cfg.ServiceName)),
		semconv.ServiceVersion(resolveServiceVersion(cfg.ServiceVersion)),
		semconv.DeploymentEnvironmentName(cfg.Environment),
	)
}
