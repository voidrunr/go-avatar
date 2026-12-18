package telemetry

import (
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

type Metrics struct {
	Registry                 *prometheus.Registry
	HTTPRequests             *prometheus.CounterVec
	HTTPDuration             *prometheus.HistogramVec
	AvatarProcessing         *prometheus.CounterVec
	AvatarProcessingDuration prometheus.Histogram
	OutboxPublished          prometheus.Counter
	OutboxFailed             prometheus.Counter
}

func NewMetrics() *Metrics {
	registry := prometheus.NewRegistry()
	registry.MustRegister(collectors.NewGoCollector())
	registry.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	factory := promauto.With(registry)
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
	case "/healthz", "/readyz", "/metrics":
		return path
	case "/api/user/register", "/api/user/login", "/api/avatars":
		return path
	}
	if strings.HasPrefix(path, "/api/avatars/") {
		if strings.HasSuffix(path, "/content") {
			return "/api/avatars/{id}/content"
		}
		return "/api/avatars/{id}"
	}
	return "unmatched"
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
