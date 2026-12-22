package main

import (
	"context"
	"errors"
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
	cfg := config.Load(true)
	baseLog := logger.New(os.Getenv("LOG_LEVEL"))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	traceCfg := telemetry.TraceConfig{
		Endpoint:    cfg.OTLPEndpoint,
		Insecure:    cfg.OTelInsecure,
		ServiceName: cfg.ServiceName,
		Environment: cfg.Environment,
	}
	shutdownTraces, err := telemetry.SetupTraces(ctx, traceCfg)
	if err != nil {
		baseLog.Error("setup traces", "err", err)
		os.Exit(1)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownTraces(shutdownCtx); err != nil {
			baseLog.Error("shutdown traces", "err", err)
		}
	}()

	otlpLogHandler, shutdownLogs, err := telemetry.SetupLogs(ctx, traceCfg)
	if err != nil {
		baseLog.Error("setup logs", "err", err)
		os.Exit(1)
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
		log.Error("connect db", "err", err)
		os.Exit(1)
	}
	defer store.Close()
	if err := migrate.Run(ctx, store.Pool); err != nil {
		log.Error("migrate", "err", err)
		os.Exit(1)
	}

	st, err := s3store.New(cfg.S3Endpoint, cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3Bucket, cfg.S3Region, cfg.S3UseSSL, cfg.S3PublicEndpoint)
	if err != nil {
		log.Error("init s3", "err", err)
		os.Exit(1)
	}
	if err := st.EnsureBucket(ctx); err != nil {
		log.Error("ensure bucket", "err", err)
		os.Exit(1)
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

	metricsMux := http.NewServeMux()
	metricsMux.Handle("GET /metrics", metrics.Handler())
	metricsMux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	metricsSrv := &http.Server{
		Addr:              cfg.MetricsAddress,
		Handler:           metricsMux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.ErrorContext(ctx, "worker metrics server", "err", err)
		}
	}()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = metricsSrv.Shutdown(shutdownCtx)
	}()

	log.InfoContext(ctx, "worker started", "queue", cfg.RabbitQueue, "metrics_addr", cfg.MetricsAddress)
	if err := consumer.Consume(ctx, handle); err != nil && ctx.Err() == nil {
		log.ErrorContext(ctx, "consume", "err", err)
		os.Exit(1)
	}
	// give in-flight log time in containers
	time.Sleep(100 * time.Millisecond)
	log.InfoContext(ctx, "worker stopped")
}
