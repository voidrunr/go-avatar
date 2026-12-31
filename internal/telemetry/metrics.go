package telemetry

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

type DBPoolStats interface {
	IdleConns() int32
	AcquiredConns() int32
	ConstructingConns() int32
	TotalConns() int32
	MaxConns() int32
}

type RuntimeMetricsSources struct {
	DBStats              func() DBPoolStats
	StorageUsage         func(context.Context) (int64, error)
	Queue                string
	QueueDepth           func(context.Context) (int, error)
	RefreshPeriod        time.Duration
	StorageRefreshPeriod time.Duration
}

const (
	defaultRefreshPeriod        = 10 * time.Second
	defaultStorageRefreshPeriod = 5 * time.Minute
	storageRefreshTimeout       = 30 * time.Second
	queueProbeTimeout           = 5 * time.Second
)

type Metrics struct {
	Registry                 *prometheus.Registry
	HTTPRequests             *prometheus.CounterVec
	HTTPDuration             *prometheus.HistogramVec
	AvatarProcessing         *prometheus.CounterVec
	AvatarProcessingDuration prometheus.Histogram
	OutboxPublished          prometheus.Counter
	OutboxFailed             prometheus.Counter
	StorageUsedBytes         prometheus.Gauge
	DBPoolConnections        *prometheus.GaugeVec
	RabbitMQQueueMessages    *prometheus.GaugeVec
}

type MetricsOption func(*metricsOptions)

type metricsOptions struct {
	storageUsage bool
}

func WithStorageUsage() MetricsOption {
	return func(opts *metricsOptions) {
		opts.storageUsage = true
	}
}

func NewMetrics(opts ...MetricsOption) *Metrics {
	var options metricsOptions
	for _, opt := range opts {
		opt(&options)
	}
	registry := prometheus.NewRegistry()
	registry.MustRegister(collectors.NewGoCollector())
	registry.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	factory := promauto.With(registry)
	storageUsedBytes := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "storage_used_bytes",
		Help: "Total number of bytes currently stored in object storage.",
	})
	if options.storageUsage {
		registry.MustRegister(storageUsedBytes)
	}
	return &Metrics{
		Registry: registry,
		HTTPRequests: factory.NewCounterVec(prometheus.CounterOpts{
			Name: "http_requests_total",
			Help: "Total number of HTTP requests.",
		}, []string{"method", "route", "code"}),
		HTTPDuration: factory.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "HTTP request duration in seconds.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		}, []string{"method", "route", "code"}),
		AvatarProcessing: factory.NewCounterVec(prometheus.CounterOpts{
			Name: "avatar_processing_total",
			Help: "Total number of processed avatar events.",
		}, []string{"status"}),
		AvatarProcessingDuration: factory.NewHistogram(prometheus.HistogramOpts{
			Name:    "avatar_processing_duration_seconds",
			Help:    "Avatar processing duration in seconds.",
			Buckets: []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30},
		}),
		OutboxPublished: factory.NewCounter(prometheus.CounterOpts{
			Name: "outbox_events_published_total",
			Help: "Total number of outbox events published.",
		}),
		OutboxFailed: factory.NewCounter(prometheus.CounterOpts{
			Name: "outbox_events_failed_total",
			Help: "Total number of outbox publish failures.",
		}),
		StorageUsedBytes: storageUsedBytes,
		DBPoolConnections: factory.NewGaugeVec(prometheus.GaugeOpts{
			Name: "db_pool_connections",
			Help: "Current number of database pool connections by state.",
		}, []string{"state"}),
		RabbitMQQueueMessages: factory.NewGaugeVec(prometheus.GaugeOpts{
			Name: "rabbitmq_queue_messages",
			Help: "Current number of messages in RabbitMQ queues.",
		}, []string{"queue"}),
	}
}

func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{
		ErrorHandling:       promhttp.ContinueOnError,
		MaxRequestsInFlight: 10,
		Timeout:             10 * time.Second,
		EnableOpenMetrics:   true,
	})
}

func (m *Metrics) HTTPMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r)
		route := RouteLabel(r)
		code := strconv.Itoa(recorder.status)
		m.HTTPRequests.WithLabelValues(r.Method, route, code).Inc()
		m.HTTPDuration.WithLabelValues(r.Method, route, code).Observe(time.Since(started).Seconds())
	})
}

func (m *Metrics) UpdateDBPoolStats(stats DBPoolStats) {
	if stats == nil {
		return
	}
	m.DBPoolConnections.WithLabelValues("idle").Set(float64(stats.IdleConns()))
	m.DBPoolConnections.WithLabelValues("acquired").Set(float64(stats.AcquiredConns()))
	m.DBPoolConnections.WithLabelValues("constructing").Set(float64(stats.ConstructingConns()))
	m.DBPoolConnections.WithLabelValues("total").Set(float64(stats.TotalConns()))
	m.DBPoolConnections.WithLabelValues("max").Set(float64(stats.MaxConns()))
}

func (m *Metrics) RunRuntimeMetrics(ctx context.Context, log *slog.Logger, sources RuntimeMetricsSources) {
	if log == nil {
		panic("telemetry: nil logger")
	}
	period := sources.RefreshPeriod
	if period <= 0 {
		period = defaultRefreshPeriod
	}
	storagePeriod := sources.StorageRefreshPeriod
	if storagePeriod <= 0 {
		storagePeriod = defaultStorageRefreshPeriod
	}
	m.RefreshRuntimeMetrics(ctx, log, sources)
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	var storageTicker *time.Ticker
	var storageTick <-chan time.Time
	if sources.StorageUsage != nil {
		storageTicker = time.NewTicker(storagePeriod)
		defer storageTicker.Stop()
		storageTick = storageTicker.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.refreshRuntime(ctx, log, sources)
		case <-storageTick:
			m.refreshStorage(ctx, log, sources)
		}
	}
}

func (m *Metrics) RefreshRuntimeMetrics(ctx context.Context, log *slog.Logger, sources RuntimeMetricsSources) {
	if log == nil {
		panic("telemetry: nil logger")
	}
	m.refreshRuntime(ctx, log, sources)
	m.refreshStorage(ctx, log, sources)
}

func (m *Metrics) refreshRuntime(ctx context.Context, log *slog.Logger, sources RuntimeMetricsSources) {
	if sources.DBStats != nil {
		m.UpdateDBPoolStats(sources.DBStats())
	}
	if sources.Queue != "" && sources.QueueDepth != nil {
		probeCtx, cancel := context.WithTimeout(ctx, queueProbeTimeout)
		depth, err := sources.QueueDepth(probeCtx)
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				log.WarnContext(ctx, "collect rabbitmq queue depth", "queue", sources.Queue, "err", err)
			}
		} else {
			m.RabbitMQQueueMessages.WithLabelValues(sources.Queue).Set(float64(depth))
		}
	}
}

func (m *Metrics) refreshStorage(ctx context.Context, log *slog.Logger, sources RuntimeMetricsSources) {
	if sources.StorageUsage == nil {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, storageRefreshTimeout)
	used, err := sources.StorageUsage(probeCtx)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			log.WarnContext(ctx, "collect storage usage", "err", err)
		}
		return
	}
	m.StorageUsedBytes.Set(float64(used))
}

func (m *Metrics) RecordAvatarProcessing(started time.Time, err error) {
	status := "success"
	if err != nil {
		status = "error"
	}
	m.AvatarProcessing.WithLabelValues(status).Inc()
	m.AvatarProcessingDuration.Observe(time.Since(started).Seconds())
}

func RecordSpanError(span trace.Span, err error) {
	if err == nil {
		return
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
}

func RouteLabel(r *http.Request) string {
	path := r.URL.Path
	switch path {
	case "/healthz", "/readyz", "/metrics",
		"/api/user/register", "/api/user/login", "/api/user/me", "/api/user/logout",
		"/api/avatars":
		return path
	}
	if token, ok := cutPathPrefix(path, "/api/share/avatars/"); ok && token != "" && !strings.Contains(token, "/") {
		return "/api/share/avatars/{token}"
	}
	if suffix, ok := cutPathPrefix(path, "/api/avatars/"); ok {
		id, rest, _ := strings.Cut(suffix, "/")
		if id == "" {
			return "unmatched"
		}
		if rest == "" {
			return "/api/avatars/{id}"
		}
		if _, nested, _ := strings.Cut(rest, "/"); nested == "" && (rest == "content" || rest == "original" || rest == "share") {
			return "/api/avatars/{id}/" + rest
		}
	}
	return "unmatched"
}

func cutPathPrefix(path, prefix string) (string, bool) {
	if !strings.HasPrefix(path, prefix) {
		return "", false
	}
	return strings.TrimPrefix(path, prefix), true
}

type statusRecorder struct {
	http.ResponseWriter
	status  int
	written bool
}

func (w *statusRecorder) WriteHeader(status int) {
	if w.written {
		return
	}
	w.status = status
	w.written = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusRecorder) Write(body []byte) (int, error) {
	if !w.written {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(body)
}

func (w *statusRecorder) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
