package telemetry

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestRouteLabel(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		path string
		want string
	}{
		{name: "health", path: "/healthz", want: "/healthz"},
		{name: "ready", path: "/readyz", want: "/readyz"},
		{name: "metrics", path: "/metrics", want: "/metrics"},
		{name: "register", path: "/api/user/register", want: "/api/user/register"},
		{name: "login", path: "/api/user/login", want: "/api/user/login"},
		{name: "me", path: "/api/user/me", want: "/api/user/me"},
		{name: "logout", path: "/api/user/logout", want: "/api/user/logout"},
		{name: "avatars", path: "/api/avatars", want: "/api/avatars"},
		{name: "avatar id", path: "/api/avatars/abc", want: "/api/avatars/{id}"},
		{name: "avatar content", path: "/api/avatars/abc/content", want: "/api/avatars/{id}/content"},
		{name: "avatar original", path: "/api/avatars/abc/original", want: "/api/avatars/{id}/original"},
		{name: "avatar share", path: "/api/avatars/abc/share", want: "/api/avatars/{id}/share"},
		{name: "shared avatar", path: "/api/share/avatars/secret-token", want: "/api/share/avatars/{token}"},
		{name: "shared avatar nested", path: "/api/share/avatars/secret-token/extra", want: "unmatched"},
		{name: "unknown avatar action", path: "/api/avatars/abc/unknown", want: "unmatched"},
		{name: "unmatched", path: "/api/unknown", want: "unmatched"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			if got := RouteLabel(req); got != tt.want {
				t.Fatalf("got=%s want=%s", got, tt.want)
			}
		})
	}
}

func TestHTTPMiddlewareRecordsMetrics(t *testing.T) {
	t.Parallel()
	metrics := NewMetrics()
	handler := metrics.HTTPMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("created"))
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/avatars", nil))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d", rec.Code)
	}
	got := testutil.ToFloat64(metrics.HTTPRequests.WithLabelValues(http.MethodPost, "/api/avatars", "201"))
	if got != 1 {
		t.Fatalf("requests=%v", got)
	}
	if count := testutil.CollectAndCount(metrics.HTTPDuration); count == 0 {
		t.Fatal("duration metrics not recorded")
	}
}

func TestRecordAvatarProcessing(t *testing.T) {
	t.Parallel()
	metrics := NewMetrics()
	metrics.RecordAvatarProcessing(time.Now().Add(-time.Millisecond), nil)
	metrics.RecordAvatarProcessing(time.Now().Add(-time.Millisecond), http.ErrHandlerTimeout)

	if got := testutil.ToFloat64(metrics.AvatarProcessing.WithLabelValues("success")); got != 1 {
		t.Fatalf("success=%v", got)
	}
	if got := testutil.ToFloat64(metrics.AvatarProcessing.WithLabelValues("error")); got != 1 {
		t.Fatalf("error=%v", got)
	}
	if count := testutil.CollectAndCount(metrics.AvatarProcessingDuration); count == 0 {
		t.Fatal("duration metrics not recorded")
	}
}

func TestMetricsHandlerExposesGoMetrics(t *testing.T) {
	t.Parallel()
	metrics := NewMetrics()
	rec := httptest.NewRecorder()
	metrics.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "go_goroutines") {
		t.Fatal("go collector metrics missing")
	}
	if strings.Contains(rec.Body.String(), "storage_used_bytes") {
		t.Fatal("storage metric exposed without storage source")
	}
}

func TestMetricsHandlerExposesStorageWhenEnabled(t *testing.T) {
	t.Parallel()
	metrics := NewMetrics(WithStorageUsage())
	metrics.StorageUsedBytes.Set(4096)
	rec := httptest.NewRecorder()
	metrics.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "storage_used_bytes 4096") {
		t.Fatal("storage metric missing")
	}
}

func TestRecordSpanError(t *testing.T) {
	t.Parallel()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	tracer := provider.Tracer("test")

	_, span := tracer.Start(context.Background(), "nil-error")
	RecordSpanError(span, nil)
	span.End()
	ended := recorder.Ended()
	if len(ended) != 1 {
		t.Fatalf("ended spans=%d", len(ended))
	}
	if ended[0].Status().Code != codes.Unset {
		t.Fatalf("nil error status=%v", ended[0].Status().Code)
	}

	want := errors.New("process failed")
	_, span = tracer.Start(context.Background(), "error")
	RecordSpanError(span, want)
	span.End()
	ended = recorder.Ended()
	if len(ended) != 2 {
		t.Fatalf("ended spans=%d", len(ended))
	}
	if ended[1].Status().Code != codes.Error || ended[1].Status().Description != want.Error() {
		t.Fatalf("error status=%v description=%q", ended[1].Status().Code, ended[1].Status().Description)
	}
	if len(ended[1].Events()) != 1 {
		t.Fatalf("error events=%d", len(ended[1].Events()))
	}
}

func TestStatusRecorder(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	recorder := &statusRecorder{ResponseWriter: rec, status: http.StatusOK}
	if recorder.Unwrap() != rec {
		t.Fatal("Unwrap did not return underlying writer")
	}

	recorder.WriteHeader(http.StatusCreated)
	recorder.WriteHeader(http.StatusInternalServerError)
	if recorder.status != http.StatusCreated || rec.Code != http.StatusCreated {
		t.Fatalf("status=%d code=%d", recorder.status, rec.Code)
	}

	rec = httptest.NewRecorder()
	recorder = &statusRecorder{ResponseWriter: rec, status: http.StatusOK}
	if _, err := recorder.Write([]byte("ok")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if recorder.status != http.StatusOK || rec.Code != http.StatusOK || rec.Body.String() != "ok" {
		t.Fatalf("status=%d code=%d body=%q", recorder.status, rec.Code, rec.Body.String())
	}
}

type fakeDBPoolStats struct {
	idle, acquired, constructing, total, max int32
}

func (s fakeDBPoolStats) IdleConns() int32         { return s.idle }
func (s fakeDBPoolStats) AcquiredConns() int32     { return s.acquired }
func (s fakeDBPoolStats) ConstructingConns() int32 { return s.constructing }
func (s fakeDBPoolStats) TotalConns() int32        { return s.total }
func (s fakeDBPoolStats) MaxConns() int32          { return s.max }

func TestRefreshRuntimeMetrics(t *testing.T) {
	t.Parallel()
	metrics := NewMetrics(WithStorageUsage())
	sources := RuntimeMetricsSources{
		DBStats: func() DBPoolStats {
			return fakeDBPoolStats{idle: 2, acquired: 3, constructing: 1, total: 6, max: 10}
		},
		StorageUsage: func(ctx context.Context) (int64, error) {
			if ctx.Err() != nil {
				t.Fatal("storage context canceled")
			}
			return 4096, nil
		},
		Queue: "avatars",
		QueueDepth: func(context.Context) (int, error) {
			return 7, nil
		},
	}
	metrics.RefreshRuntimeMetrics(context.Background(), slog.New(slog.NewTextHandler(io.Discard, nil)), sources)

	for state, want := range map[string]float64{"idle": 2, "acquired": 3, "constructing": 1, "total": 6, "max": 10} {
		if got := testutil.ToFloat64(metrics.DBPoolConnections.WithLabelValues(state)); got != want {
			t.Fatalf("state=%s got=%v want=%v", state, got, want)
		}
	}
	if got := testutil.ToFloat64(metrics.StorageUsedBytes); got != 4096 {
		t.Fatalf("storage=%v", got)
	}
	if got := testutil.ToFloat64(metrics.RabbitMQQueueMessages.WithLabelValues("avatars")); got != 7 {
		t.Fatalf("queue=%v", got)
	}
}

func TestRefreshRuntimeMetricsHandlesErrors(t *testing.T) {
	t.Parallel()
	metrics := NewMetrics(WithStorageUsage())
	sources := RuntimeMetricsSources{
		StorageUsage: func(context.Context) (int64, error) {
			return 0, errors.New("s3 down")
		},
		Queue: "avatars",
		QueueDepth: func(context.Context) (int, error) {
			return 0, errors.New("broker down")
		},
	}
	metrics.RefreshRuntimeMetrics(context.Background(), slog.New(slog.NewTextHandler(io.Discard, nil)), sources)
	metrics.UpdateDBPoolStats(nil)

	if got := testutil.ToFloat64(metrics.StorageUsedBytes); got != 0 {
		t.Fatalf("storage=%v", got)
	}
	if got := testutil.ToFloat64(metrics.RabbitMQQueueMessages.WithLabelValues("avatars")); got != 0 {
		t.Fatalf("queue=%v", got)
	}
}

func TestRefreshRuntimeMetricsSkipsCanceledLogs(t *testing.T) {
	t.Parallel()
	metrics := NewMetrics(WithStorageUsage())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	metrics.RefreshRuntimeMetrics(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), RuntimeMetricsSources{
		StorageUsage: func(ctx context.Context) (int64, error) {
			return 0, ctx.Err()
		},
		Queue: "avatars",
		QueueDepth: func(ctx context.Context) (int, error) {
			return 0, ctx.Err()
		},
	})
}

func TestRuntimeMetricsRequireLogger(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		call func()
	}{
		{
			name: "refresh",
			call: func() {
				NewMetrics().RefreshRuntimeMetrics(context.Background(), nil, RuntimeMetricsSources{})
			},
		},
		{
			name: "run",
			call: func() {
				NewMetrics().RunRuntimeMetrics(context.Background(), nil, RuntimeMetricsSources{})
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic for nil logger")
				}
			}()
			tt.call()
		})
	}
}

func TestRunRuntimeMetricsStopsOnCancel(t *testing.T) {
	t.Parallel()
	metrics := NewMetrics(WithStorageUsage())
	ctx, cancel := context.WithCancel(context.Background())
	called := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		metrics.RunRuntimeMetrics(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), RuntimeMetricsSources{
			StorageUsage: func(context.Context) (int64, error) {
				select {
				case called <- struct{}{}:
				default:
				}
				return 1, nil
			},
		})
	}()
	select {
	case <-called:
	case <-time.After(time.Second):
		t.Fatal("initial refresh did not run")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runtime metrics loop did not stop")
	}
}

func TestRunRuntimeMetricsDoesNotRefreshStorageOnRuntimeTicker(t *testing.T) {
	t.Parallel()
	metrics := NewMetrics(WithStorageUsage())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var storageCalls atomic.Int32
	var queueCalls atomic.Int32
	firstStorageTimeout := make(chan time.Duration, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		metrics.RunRuntimeMetrics(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), RuntimeMetricsSources{
			RefreshPeriod:        5 * time.Millisecond,
			StorageRefreshPeriod: time.Hour,
			Queue:                "avatars",
			QueueDepth: func(context.Context) (int, error) {
				queueCalls.Add(1)
				return 1, nil
			},
			StorageUsage: func(ctx context.Context) (int64, error) {
				call := storageCalls.Add(1)
				remaining := time.Duration(0)
				if deadline, ok := ctx.Deadline(); ok {
					remaining = time.Until(deadline)
				}
				if call == 1 {
					firstStorageTimeout <- remaining
				}
				return 1, nil
			},
		})
	}()

	select {
	case remaining := <-firstStorageTimeout:
		if remaining <= 0 || remaining > storageRefreshTimeout+time.Second || remaining < 20*time.Second {
			t.Fatalf("storage timeout remaining=%v", remaining)
		}
	case <-time.After(time.Second):
		t.Fatal("initial storage refresh did not run")
	}
	waitForCounter(t, &queueCalls, 10, 2*time.Second)
	if got := storageCalls.Load(); got != 1 {
		t.Fatalf("storage calls=%d, want 1 after runtime refreshes", got)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runtime metrics loop did not stop")
	}
}

func TestRunRuntimeMetricsRefreshesStorageOnStorageTicker(t *testing.T) {
	t.Parallel()
	metrics := NewMetrics(WithStorageUsage())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var storageCalls atomic.Int32
	var queueCalls atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		metrics.RunRuntimeMetrics(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), RuntimeMetricsSources{
			RefreshPeriod:        time.Hour,
			StorageRefreshPeriod: 10 * time.Millisecond,
			Queue:                "avatars",
			QueueDepth: func(context.Context) (int, error) {
				queueCalls.Add(1)
				return 1, nil
			},
			StorageUsage: func(context.Context) (int64, error) {
				storageCalls.Add(1)
				return 1, nil
			},
		})
	}()

	waitForCounter(t, &storageCalls, 2, 2*time.Second)
	if got := queueCalls.Load(); got != 1 {
		t.Fatalf("queue calls=%d, want 1 after storage refreshes", got)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runtime metrics loop did not stop")
	}
}

func waitForCounter(t *testing.T, counter *atomic.Int32, want int32, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for counter.Load() < want {
		if time.Now().After(deadline) {
			t.Fatalf("counter=%d, want at least %d", counter.Load(), want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}
