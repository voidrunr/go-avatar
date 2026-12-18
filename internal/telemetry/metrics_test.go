package telemetry

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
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
		{name: "avatars", path: "/api/avatars", want: "/api/avatars"},
		{name: "avatar id", path: "/api/avatars/abc", want: "/api/avatars/{id}"},
		{name: "avatar content", path: "/api/avatars/abc/content", want: "/api/avatars/{id}/content"},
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
}
