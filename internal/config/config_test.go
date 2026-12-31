package config

import (
	"testing"
	"time"
)

func TestLoadUsesEnvironmentOverrides(t *testing.T) {
	t.Setenv(EnvRunAddress, ":9090")
	t.Setenv(EnvJWTTTL, "2h")
	t.Setenv(EnvCookieSecure, "true")
	t.Setenv(EnvS3UseSSL, "true")
	t.Setenv(EnvValkeyDB, "3")
	t.Setenv(EnvRateLimitRPS, "25")
	t.Setenv(EnvRateLimitBurst, "50")
	t.Setenv(EnvUploadMaxBytes, "1048576")
	t.Setenv(EnvOTLPEndpoint, "http://collector:4318")
	t.Setenv(EnvOTelInsecure, "false")
	t.Setenv(EnvServiceName, "go-avatar-test")
	t.Setenv(EnvServiceVersion, "1.2.3")
	t.Setenv(EnvEnvironment, "test")

	cfg := Load(false)

	if cfg.RunAddress != ":9090" {
		t.Fatalf("run address=%s", cfg.RunAddress)
	}
	if cfg.JWTTTL != 2*time.Hour {
		t.Fatalf("jwt ttl=%v", cfg.JWTTTL)
	}
	if !cfg.S3UseSSL || !cfg.CookieSecure || cfg.OTelInsecure {
		t.Fatalf("bool flags ssl=%v cookie_secure=%v insecure=%v", cfg.S3UseSSL, cfg.CookieSecure, cfg.OTelInsecure)
	}
	if cfg.ValkeyDB != 3 || cfg.RateLimitRPS != 25 || cfg.RateLimitBurst != 50 {
		t.Fatalf("ints db=%d rps=%d burst=%d", cfg.ValkeyDB, cfg.RateLimitRPS, cfg.RateLimitBurst)
	}
	if cfg.UploadMaxBytes != 1<<20 {
		t.Fatalf("max bytes=%d", cfg.UploadMaxBytes)
	}
	if cfg.OTLPEndpoint != "http://collector:4318" || cfg.ServiceName != "go-avatar-test" || cfg.ServiceVersion != "1.2.3" || cfg.Environment != "test" {
		t.Fatalf("telemetry endpoint=%s service=%s version=%s env=%s", cfg.OTLPEndpoint, cfg.ServiceName, cfg.ServiceVersion, cfg.Environment)
	}
}

func TestLoadDefaults(t *testing.T) {
	t.Setenv(EnvOTLPEndpoint, "")
	t.Setenv(EnvOTelInsecure, "")
	t.Setenv(EnvServiceVersion, "")
	cfg := Load(false)
	if cfg.JWTTTL != 24*time.Hour {
		t.Fatalf("jwt ttl=%v", cfg.JWTTTL)
	}
	if cfg.OTLPEndpoint != "" || !cfg.OTelInsecure || cfg.CookieSecure {
		t.Fatalf("telemetry endpoint=%q insecure=%v cookie_secure=%v", cfg.OTLPEndpoint, cfg.OTelInsecure, cfg.CookieSecure)
	}
	if cfg.UploadMaxBytes != 5<<20 {
		t.Fatalf("max bytes=%d", cfg.UploadMaxBytes)
	}
	if cfg.ServiceVersion != "dev" {
		t.Fatalf("version=%s", cfg.ServiceVersion)
	}
}
