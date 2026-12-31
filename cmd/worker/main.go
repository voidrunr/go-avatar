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
	baseLog := logger.New(os.Getenv("LOG_LEVEL"))
	if err := run(baseLog); err != nil {
		os.Exit(1)
	}
}

type telemetryHooks struct {
	setupTraces func(context.Context, telemetry.Config) (telemetry.Shutdown, error)
	setupLogs   func(context.Context, telemetry.Config) (slog.Handler, telemetry.Shutdown, error)
	newLog      func(string, slog.Handler, string, string) *slog.Logger
}

func run(baseLog *slog.Logger) error {
	return runWithTelemetry(baseLog, telemetryHooks{
		setupTraces: telemetry.SetupTraces,
		setupLogs:   telemetry.SetupLogs,
		newLog:      logger.NewWithOTLP,
	})
}

func runWithTelemetry(baseLog *slog.Logger, hooks telemetryHooks) (retErr error) {
	cfg := config.Load(true)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	telemetryCfg := telemetry.Config{
		Endpoint:       cfg.OTLPEndpoint,
		Insecure:       cfg.OTelInsecure,
		ServiceName:    cfg.ServiceName,
		ServiceVersion: cfg.ServiceVersion,
		Environment:    cfg.Environment,
	}
	shutdownTraces, err := hooks.setupTraces(ctx, telemetryCfg)
	if err != nil {
		baseLog.Error("worker telemetry setup failed", "stage", "setup traces", "err", err)
		return fmt.Errorf("setup traces: %w", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownTraces(shutdownCtx); err != nil {
			baseLog.Error("shutdown traces", "err", err)
		}
	}()

	otlpLogHandler, shutdownLogs, err := hooks.setupLogs(ctx, telemetryCfg)
	if err != nil {
		baseLog.Error("worker telemetry setup failed", "stage", "setup logs", "err", err)
		return fmt.Errorf("setup logs: %w", err)
	}
	log := hooks.newLog(os.Getenv("LOG_LEVEL"), otlpLogHandler, cfg.ServiceName, cfg.Environment)
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownLogs(shutdownCtx); err != nil {
			baseLog.Error("shutdown logs", "err", err)
		}
	}()
	defer func() {
		if retErr != nil {
			log.Error("worker failed", "err", retErr)
		}
	}()

	store, err := postgres.New(ctx, cfg.DatabaseURI)
	if err != nil {
		return fmt.Errorf("connect db: %w", err)
	}
	defer store.Close()

	if err := migrate.Run(ctx, store.Pool); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}

	st, err := s3store.New(cfg.S3Endpoint, cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3Bucket, cfg.S3Region, cfg.S3UseSSL, cfg.S3PublicEndpoint)
	if err != nil {
		return fmt.Errorf("init s3: %w", err)
	}
	if err := st.EnsureBucket(ctx); err != nil {
		return fmt.Errorf("ensure bucket: %w", err)
	}

	consumer := rabbitmq.NewConsumer(cfg.RabbitURL, cfg.RabbitQueue, log)
	metrics := telemetry.NewMetrics(telemetry.WithStorageUsage())
	worker := service.NewWorker(store, store, st, log, metrics)
	tracer := otel.Tracer(cfg.ServiceName)
	handle := func(ctx context.Context, body []byte) error {
		ctx, span := tracer.Start(ctx, "worker.process_avatar")
		defer span.End()
		err := worker.HandleWithRetry(ctx, body, 3)
		telemetry.RecordSpanError(span, err)
		return err
	}

	metricsMux := newWorkerMux(metrics, func(ctx context.Context) error {
		if !consumer.Ready() {
			return errors.New("consumer not connected")
		}
		return store.Ping(ctx)
	})
	metricsSrv := &http.Server{
		Addr:              cfg.MetricsAddress,
		Handler:           metricsMux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := metricsSrv.Shutdown(shutdownCtx); err != nil {
			log.Error("shutdown metrics server", "err", err)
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
		waitCtx, waitCancel := context.WithTimeout(context.Background(), 10*time.Second)
		runErr = awaitWorkerConsumer(waitCtx, consumeErr, runErr)
		waitCancel()
	}
	<-metricsDone
	if runErr == nil {
		log.InfoContext(runCtx, "worker stopped")
	}
	return runErr
}

func newWorkerMux(metrics *telemetry.Metrics, ready func(context.Context) error) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", metrics.Handler())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if ready != nil {
			if err := ready(ctx); err != nil {
				http.Error(w, "not ready", http.StatusServiceUnavailable)
				return
			}
		}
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
	case err := <-consumeErr:
		consumeReturned = true
		if err != nil {
			runErr = fmt.Errorf("consume: %w", err)
		}
	}
	return runErr, consumeReturned
}

func awaitWorkerConsumer(ctx context.Context, consumeErr <-chan error, runErr error) error {
	select {
	case err := <-consumeErr:
		if err != nil && runErr == nil {
			return fmt.Errorf("consume: %w", err)
		}
		return runErr
	case <-ctx.Done():
		return errors.Join(runErr, fmt.Errorf("wait for consumer shutdown: %w", ctx.Err()))
	}
}
