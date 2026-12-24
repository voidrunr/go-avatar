package config

import (
	"flag"
	"os"
	"strconv"
	"time"
)

type Config struct {
	RunAddress       string
	MetricsAddress   string
	DatabaseURI      string
	JWTSecret        string
	JWTTTL           time.Duration
	CookieSecure     bool
	S3Endpoint       string
	S3PublicEndpoint string
	S3AccessKey      string
	S3SecretKey      string
	S3Bucket         string
	S3Region         string
	S3UseSSL         bool
	RabbitURL        string
	RabbitQueue      string
	ValkeyAddr       string
	ValkeyPassword   string
	ValkeyDB         int
	RateLimitRPS     int
	RateLimitBurst   int
	UploadMaxBytes   int64
	OTLPEndpoint     string
	OTelInsecure     bool
	ServiceName      string
	ServiceVersion   string
	Environment      string
}

const (
	EnvRunAddress       = "RUN_ADDRESS"
	EnvMetricsAddress   = "METRICS_ADDR"
	EnvDatabaseURI      = "DATABASE_URI"
	EnvJWTSecret        = "JWT_SECRET"
	EnvJWTTTL           = "JWT_TTL"
	EnvCookieSecure     = "COOKIE_SECURE"
	EnvS3Endpoint       = "S3_ENDPOINT"
	EnvS3PublicEndpoint = "S3_PUBLIC_ENDPOINT"
	EnvS3AccessKey      = "S3_ACCESS_KEY"
	EnvS3SecretKey      = "S3_SECRET_KEY"
	EnvS3Bucket         = "S3_BUCKET"
	EnvS3Region         = "S3_REGION"
	EnvS3UseSSL         = "S3_USE_SSL"
	EnvRabbitURL        = "RABBITMQ_URL"
	EnvRabbitQueue      = "RABBITMQ_QUEUE"
	EnvValkeyAddr       = "VALKEY_ADDR"
	EnvValkeyPassword   = "VALKEY_PASSWORD"
	EnvValkeyDB         = "VALKEY_DB"
	EnvRateLimitRPS     = "RATE_LIMIT_RPS"
	EnvRateLimitBurst   = "RATE_LIMIT_BURST"
	EnvUploadMaxBytes   = "UPLOAD_MAX_BYTES"
	EnvOTLPEndpoint     = "OTEL_EXPORTER_OTLP_ENDPOINT"
	EnvOTelInsecure     = "OTEL_EXPORTER_OTLP_INSECURE"
	EnvServiceName      = "SERVICE_NAME"
	EnvServiceVersion   = "SERVICE_VERSION"
	EnvEnvironment      = "ENVIRONMENT"
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		n, err := strconv.Atoi(v)
		if err == nil {
			return n
		}
	}
	return def
}

func envInt64(key string, def int64) int64 {
	if v := os.Getenv(key); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err == nil {
			return n
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		b, err := strconv.ParseBool(v)
		if err == nil {
			return b
		}
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		d, err := time.ParseDuration(v)
		if err == nil {
			return d
		}
	}
	return def
}

func Load(parseArgs bool) Config {
	fs := flag.NewFlagSet("go-avatar", flag.ContinueOnError)
	runAddr := fs.String("a", ":8080", "server address")
	dbURI := fs.String("d", "postgres://avatar:avatar@localhost:5432/avatar?sslmode=disable", "database uri")
	if parseArgs {
		_ = fs.Parse(os.Args[1:])
	}
	return Config{
		RunAddress:       envOr(EnvRunAddress, *runAddr),
		MetricsAddress:   envOr(EnvMetricsAddress, ":9091"),
		DatabaseURI:      envOr(EnvDatabaseURI, *dbURI),
		JWTSecret:        envOr(EnvJWTSecret, "dev-secret-change-me"),
		JWTTTL:           envDuration(EnvJWTTTL, 24*time.Hour),
		CookieSecure:     envBool(EnvCookieSecure, false),
		S3Endpoint:       envOr(EnvS3Endpoint, "http://localhost:9000"),
		S3PublicEndpoint: envOr(EnvS3PublicEndpoint, envOr(EnvS3Endpoint, "http://localhost:9000")),
		S3AccessKey:      envOr(EnvS3AccessKey, "rustfsadmin"),
		S3SecretKey:      envOr(EnvS3SecretKey, "rustfsadmin"),
		S3Bucket:         envOr(EnvS3Bucket, "avatars"),
		S3Region:         envOr(EnvS3Region, "us-east-1"),
		S3UseSSL:         envBool(EnvS3UseSSL, false),
		RabbitURL:        envOr(EnvRabbitURL, "amqp://avatar:avatar@localhost:5672/"),
		RabbitQueue:      envOr(EnvRabbitQueue, "avatar.uploaded"),
		ValkeyAddr:       envOr(EnvValkeyAddr, "localhost:6379"),
		ValkeyPassword:   envOr(EnvValkeyPassword, ""),
		ValkeyDB:         envInt(EnvValkeyDB, 0),
		RateLimitRPS:     envInt(EnvRateLimitRPS, 10),
		RateLimitBurst:   envInt(EnvRateLimitBurst, 20),
		UploadMaxBytes:   envInt64(EnvUploadMaxBytes, 5<<20),
		OTLPEndpoint:     os.Getenv(EnvOTLPEndpoint),
		OTelInsecure:     envBool(EnvOTelInsecure, true),
		ServiceName:      envOr(EnvServiceName, "go-avatar"),
		ServiceVersion:   envOr(EnvServiceVersion, "dev"),
		Environment:      envOr(EnvEnvironment, "dev"),
	}
}
