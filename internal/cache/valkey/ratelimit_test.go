package valkey

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type fakeAllower struct {
	allowed    bool
	retryAfter time.Duration
	err        error
	key        string
	rps        int
	burst      int
}

func (f *fakeAllower) Allow(_ context.Context, key string, rps int, burst int, _ time.Time) (bool, time.Duration, error) {
	f.key = key
	f.rps = rps
	f.burst = burst
	return f.allowed, f.retryAfter, f.err
}

func TestNewLimiterDefaults(t *testing.T) {
	t.Parallel()
	limiter := NewLimiter(nil, 0, 0)
	if limiter.rps != 10 || limiter.burst != 10 {
		t.Fatalf("limiter=%+v", limiter)
	}
}

func TestLimiterMiddleware(t *testing.T) {
	t.Parallel()
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	allower := &fakeAllower{allowed: true}
	limiter := NewLimiter(allower, 3, 5)
	req := httptest.NewRequest(http.MethodGet, "/api/avatars", nil)
	req.RemoteAddr = "203.0.113.7:1234"
	rec := httptest.NewRecorder()
	limiter.Middleware(next).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("allowed status=%d", rec.Code)
	}
	if allower.key != "rl:tb:203.0.113.7:/api/avatars" || allower.rps != 3 || allower.burst != 5 {
		t.Fatalf("allower=%+v", allower)
	}

	allower = &fakeAllower{allowed: false, retryAfter: 1500 * time.Millisecond}
	limiter = NewLimiter(allower, 3, 5)
	rec = httptest.NewRecorder()
	limiter.Middleware(next).ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("blocked status=%d", rec.Code)
	}
	if rec.Header().Get("Retry-After") != "2" {
		t.Fatalf("retry-after=%q", rec.Header().Get("Retry-After"))
	}

	allower = &fakeAllower{err: errors.New("valkey down")}
	limiter = NewLimiter(allower, 1, 1)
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
