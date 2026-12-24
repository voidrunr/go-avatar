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

	"github.com/voidrunr/go-avatar/internal/config"
	"github.com/voidrunr/go-avatar/internal/logger"
	"github.com/voidrunr/go-avatar/internal/migrate"
	"github.com/voidrunr/go-avatar/internal/queue/rabbitmq"
	"github.com/voidrunr/go-avatar/internal/repository/postgres"
	"github.com/voidrunr/go-avatar/internal/service"
	s3store "github.com/voidrunr/go-avatar/internal/storage/s3"
	"github.com/voidrunr/go-avatar/internal/telemetry"
	"go.opentelemetry.io/otel"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "worker:", err)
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

	consumer := rabbitmq.NewConsumer(cfg.RabbitURL, cfg.RabbitQueue, log)
	metrics := telemetry.NewMetrics()
	worker := service.NewWorker(store, store, st, log, metrics)
	tracer := otel.Tracer(cfg.ServiceName)
	handle := func(ctx context.Context, body []byte) error {
		ctx, span := tracer.Start(ctx, "worker.process_avatar")
		defer span.End()
		err := worker.HandleWithRetry(ctx, body, 3)
		telemetry.RecordSpanError(span, err)
		return err
	}

	metricsMux := newWorkerMux(metrics)
	metricsSrv := &http.Server{
		Addr:              cfg.MetricsAddress,
		Handler:           metricsMux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := metricsSrv.Shutdown(shutdownCtx); err != nil {
			baseLog.Error("shutdown metrics server", "err", err)
		}
	}()

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	metricsDone := make(chan struct{})
	go func() {
		defer close(metricsDone)
		metrics.RunRuntimeMetrics(runCtx, log, telemetry.RuntimeMetricsSources{
			DBStats:      func() telemetry.DBPoolStats { return store.Pool.Stat() },
			StorageUsage: st.Usage,
		})
	}()

	metricsErr := make(chan error, 1)
	go func() {
		if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			metricsErr <- fmt.Errorf("worker metrics server: %w", err)
		}
	}()

	consumeErr := make(chan error, 1)
	go func() {
		consumeErr <- consumer.Consume(runCtx, handle)
	}()

	log.InfoContext(runCtx, "worker started", "queue", cfg.RabbitQueue, "metrics_addr", cfg.MetricsAddress)

	runErr, consumeReturned := waitForWorker(ctx, metricsErr, consumeErr, log)

	cancel()

	if !consumeReturned {
		runErr = awaitWorkerConsumer(runCtx, consumeErr, runErr, log)
	}
	<-metricsDone
	if runErr == nil {
		log.InfoContext(runCtx, "worker stopped")
	}
	return runErr
}

func newWorkerMux(metrics *telemetry.Metrics) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", metrics.Handler())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	return mux
}

func waitForWorker(ctx context.Context, metricsErr, consumeErr <-chan error, log *slog.Logger) (runErr error, consumeReturned bool) {
	select {
	case <-ctx.Done():
		log.InfoContext(ctx, "shutting down worker")
	case err := <-metricsErr:
		runErr = err
		log.ErrorContext(ctx, "worker metrics server", "err", err)
	case err := <-consumeErr:
		consumeReturned = true
		if err != nil {
			runErr = fmt.Errorf("consume: %w", err)
		} else if ctx.Err() == nil {
			runErr = errors.New("consume stopped unexpectedly")
		}
		if runErr != nil {
			log.ErrorContext(ctx, "consume", "err", runErr)
		}
	}
	return runErr, consumeReturned
}

func awaitWorkerConsumer(ctx context.Context, consumeErr <-chan error, runErr error, log *slog.Logger) error {
	if err := <-consumeErr; err != nil && runErr == nil {
		runErr = fmt.Errorf("consume: %w", err)
		log.ErrorContext(ctx, "consume", "err", err)
	}
	return runErr
}
