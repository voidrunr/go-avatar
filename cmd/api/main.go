package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/voidrunr/go-avatar/internal/cache/valkey"
	"github.com/voidrunr/go-avatar/internal/config"
	"github.com/voidrunr/go-avatar/internal/domain"
	"github.com/voidrunr/go-avatar/internal/logger"
	"github.com/voidrunr/go-avatar/internal/migrate"
	"github.com/voidrunr/go-avatar/internal/outbox"
	"github.com/voidrunr/go-avatar/internal/queue/rabbitmq"
	"github.com/voidrunr/go-avatar/internal/repository/postgres"
	"github.com/voidrunr/go-avatar/internal/service"
	s3store "github.com/voidrunr/go-avatar/internal/storage/s3"
	"github.com/voidrunr/go-avatar/internal/telemetry"
	httptransport "github.com/voidrunr/go-avatar/internal/transport/http"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

type tracedPublisher struct {
	inner interface {
		Publish(context.Context, domain.OutboxEvent) error
	}
	tracer  trace.Tracer
	metrics *telemetry.Metrics
}

func (p tracedPublisher) Publish(ctx context.Context, event domain.OutboxEvent) error {
	ctx, span := p.tracer.Start(ctx, "outbox.publish",
		trace.WithSpanKind(trace.SpanKindProducer),
	)
	defer span.End()
	err := p.inner.Publish(ctx, event)
	telemetry.RecordSpanError(span, err)
	if err != nil {
		p.metrics.OutboxFailed.Inc()
		return err
	}
	p.metrics.OutboxPublished.Inc()
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "api:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg := config.Load(true)
	baseLog := logger.New(os.Getenv("LOG_LEVEL"))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	telemetryCfg := telemetry.Config{
		Endpoint:       cfg.OTLPEndpoint,
		Insecure:       cfg.OTelInsecure,
		ServiceName:    cfg.ServiceName,
		ServiceVersion: cfg.ServiceVersion,
		Environment:    cfg.Environment,
	}
	shutdownTraces, err := telemetry.SetupTraces(ctx, telemetryCfg)
	if err != nil {
		return fmt.Errorf("setup traces: %w", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownTraces(shutdownCtx); err != nil {
			baseLog.Error("shutdown traces", "err", err)
		}
	}()

	otlpLogHandler, shutdownLogs, err := telemetry.SetupLogs(ctx, telemetryCfg)
	if err != nil {
		return fmt.Errorf("setup logs: %w", err)
	}
	log := logger.NewWithOTLP(os.Getenv("LOG_LEVEL"), otlpLogHandler, cfg.ServiceName, cfg.Environment)
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownLogs(shutdownCtx); err != nil {
			baseLog.Error("shutdown logs", "err", err)
		}
	}()

	store, err := postgres.New(ctx, cfg.DatabaseURI)
	if err != nil {
		log.ErrorContext(ctx, "connect db", "err", err)
		return fmt.Errorf("connect db: %w", err)
	}
	defer store.Close()

	if err := migrate.Run(ctx, store.Pool); err != nil {
		log.ErrorContext(ctx, "migrate", "err", err)
		return fmt.Errorf("migrate: %w", err)
	}

	st, err := s3store.New(cfg.S3Endpoint, cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3Bucket, cfg.S3Region, cfg.S3UseSSL, cfg.S3PublicEndpoint)
	if err != nil {
		log.ErrorContext(ctx, "init s3", "err", err)
		return fmt.Errorf("init s3: %w", err)
	}
	if err := st.EnsureBucket(ctx); err != nil {
		log.ErrorContext(ctx, "ensure bucket", "err", err)
		return fmt.Errorf("ensure bucket: %w", err)
	}

	cache, err := valkey.New(cfg.ValkeyAddr, cfg.ValkeyPassword, cfg.ValkeyDB)
	if err != nil {
		log.ErrorContext(ctx, "init valkey", "err", err)
		return fmt.Errorf("init valkey: %w", err)
	}
	defer cache.Close()

	pub, err := rabbitmq.NewPublisher(cfg.RabbitURL, cfg.RabbitQueue)
	if err != nil {
		log.ErrorContext(ctx, "init rabbit publisher", "err", err)
		return fmt.Errorf("init rabbit publisher: %w", err)
	}
	defer func() { _ = pub.Close() }()

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	metrics := telemetry.NewMetrics()
	metricsDone := make(chan struct{})
	go func() {
		defer close(metricsDone)
		metrics.RunRuntimeMetrics(runCtx, log, telemetry.RuntimeMetricsSources{
			DBStats:      func() telemetry.DBPoolStats { return store.Pool.Stat() },
			StorageUsage: st.Usage,
			Queue:        cfg.RabbitQueue,
			QueueDepth:   pub.QueueDepth,
		})
	}()
	tracer := otel.Tracer(cfg.ServiceName)

	authSvc := service.NewAuthService(store, cfg.JWTSecret, cfg.JWTTTL)
	avatarSvc := service.NewAvatarService(store, store, st, cache, store)
	limiter := valkey.NewLimiter(cache, cfg.RateLimitRPS, cfg.RateLimitBurst)
	ready := func(ctx context.Context) error {
		if err := store.Pool.Ping(ctx); err != nil {
			return err
		}
		if err := st.Health(ctx); err != nil {
			return err
		}
		return pub.Health(ctx)
	}
	handler := httptransport.New(authSvc, avatarSvc, log, cfg.UploadMaxBytes, limiter.Middleware, cfg.CookieSecure, cfg.JWTTTL, ready)

	mux := http.NewServeMux()
	mux.Handle("/", handler.Routes())
	mux.Handle("GET /metrics", metrics.Handler())

	spanName := func(_ string, r *http.Request) string {
		return r.Method + " " + telemetry.RouteLabel(r)
	}
	httpHandler := metrics.HTTPMiddleware(otelhttp.NewHandler(mux, "api", otelhttp.WithSpanNameFormatter(spanName)))

	srv := &http.Server{
		Addr:              cfg.RunAddress,
		Handler:           httpHandler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	publisher := tracedPublisher{inner: pub, tracer: tracer, metrics: metrics}
	outboxWorker := outbox.New(store, publisher, log, 2*time.Second, 20)
	outboxDone := make(chan struct{})
	go func() {
		defer close(outboxDone)
		outboxWorker.Run(runCtx)
	}()

	serverErr := make(chan error, 1)
	go func() {
		log.InfoContext(runCtx, "api listening", "addr", cfg.RunAddress)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- fmt.Errorf("http server: %w", err)
		}
	}()

	runErr := waitForAPI(ctx, serverErr, log)

	cancel()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.ErrorContext(shutdownCtx, "shutdown http server", "err", err)
		if runErr == nil {
			runErr = fmt.Errorf("shutdown http server: %w", err)
		}
	}

	<-outboxDone
	<-metricsDone
	return runErr
}

func waitForAPI(ctx context.Context, serverErr <-chan error, log *slog.Logger) error {
	select {
	case <-ctx.Done():
		log.InfoContext(ctx, "shutting down api")
		return nil
	case err := <-serverErr:
		log.ErrorContext(ctx, "http server", "err", err)
		return err
	}
}
