package main

import (
	"context"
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
	log := logger.New(os.Getenv("LOG_LEVEL"))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	shutdownTraces, err := telemetry.SetupTraces(ctx, telemetry.TraceConfig{
		Endpoint:    cfg.OTLPEndpoint,
		Insecure:    cfg.OTelInsecure,
		ServiceName: cfg.ServiceName,
		Environment: cfg.Environment,
	})
	if err != nil {
		log.Error("setup traces", "err", err)
		os.Exit(1)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownTraces(shutdownCtx); err != nil {
			log.Error("shutdown traces", "err", err)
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

	consumer, err := rabbitmq.NewConsumer(cfg.RabbitURL, cfg.RabbitQueue, log)
	if err != nil {
		log.Error("init consumer", "err", err)
		os.Exit(1)
	}
	defer func() { _ = consumer.Close() }()

	worker := service.NewWorker(store, store, st, log)
	tracer := otel.Tracer(cfg.ServiceName)
	handle := func(ctx context.Context, body []byte) error {
		ctx, span := tracer.Start(ctx, "worker.process_avatar")
		defer span.End()
		err := worker.Handle(ctx, body)
		telemetry.RecordSpanError(span, err)
		return err
	}
	log.Info("worker started", "queue", cfg.RabbitQueue)
	if err := consumer.Consume(ctx, handle); err != nil && ctx.Err() == nil {
		log.Error("consume", "err", err)
		os.Exit(1)
	}
	// give in-flight log time in containers
	time.Sleep(100 * time.Millisecond)
	log.Info("worker stopped")
}
