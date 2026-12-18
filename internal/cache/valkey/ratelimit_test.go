package valkey

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type fakeCounter struct {
	n      int64
	err    error
	key    string
	window time.Duration
}

func (f *fakeCounter) Incr(_ context.Context, key string, window time.Duration) (int64, error) {
	f.key = key
	f.window = window
	return f.n, f.err
}

func TestNewLimiterDefaults(t *testing.T) {
	t.Parallel()
	limiter := NewLimiter(nil, 0, 0)
	if limiter.limit != 10 || limiter.window != time.Minute {
		t.Fatalf("limiter=%+v", limiter)
	}
}

func TestLimiterMiddleware(t *testing.T) {
	t.Parallel()
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	counter := &fakeCounter{n: 3}
	limiter := NewLimiter(counter, 3, 5*time.Second)
	req := httptest.NewRequest(http.MethodGet, "/api/avatars", nil)
	req.RemoteAddr = "203.0.113.7:1234"
	rec := httptest.NewRecorder()
	limiter.Middleware(next).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("allowed status=%d", rec.Code)
	}
	if counter.key != "rl:203.0.113.7:/api/avatars" || counter.window != 5*time.Second {
		t.Fatalf("counter=%+v", counter)
	}

	counter = &fakeCounter{n: 4}
	limiter = NewLimiter(counter, 3, 5*time.Second)
	rec = httptest.NewRecorder()
	limiter.Middleware(next).ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("blocked status=%d", rec.Code)
	}
	if rec.Header().Get("Retry-After") != "60" {
		t.Fatalf("retry-after=%q", rec.Header().Get("Retry-After"))
	}

	counter = &fakeCounter{err: errors.New("valkey down")}
	limiter = NewLimiter(counter, 1, time.Second)
	rec = httptest.NewRecorder()
	limiter.Middleware(next).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("fail-open status=%d", rec.Code)
	}
}

func TestClientIP(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		xff  string
		addr string
		want string
	}{
		{name: "forwarded", xff: "203.0.113.1, 10.0.0.1", addr: "10.0.0.2:1234", want: "203.0.113.1"},
		{name: "invalid forwarded", xff: "not-an-ip", addr: "10.0.0.2:1234", want: "not-an-ip"},
		{name: "remote addr", addr: "10.0.0.2:1234", want: "10.0.0.2"},
		{name: "raw remote addr", addr: "bad-addr", want: "bad-addr"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tt.addr
			if tt.xff != "" {
				req.Header.Set("X-Forwarded-For", tt.xff)
			}
			if got := clientIP(req); got != tt.want {
				t.Fatalf("clientIP=%q want=%q", got, tt.want)
			}
		})
	}
}

func TestNewRejectsInvalidAddress(t *testing.T) {
	t.Parallel()
	if _, err := New("bad address", "", 0); err == nil {
		t.Fatal("expected valkey client error")
	}
}
