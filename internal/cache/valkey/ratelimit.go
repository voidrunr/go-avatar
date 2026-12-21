package valkey

import (
	"context"
	"math"
	"net"
	"net/http"
	"strconv"
	"time"
)

type Allower interface {
	Allow(ctx context.Context, key string, rps int, burst int, now time.Time) (bool, time.Duration, error)
}

type Limiter struct {
	cache Allower
	rps   int
	burst int
}

func NewLimiter(cache Allower, rps int, burst int) *Limiter {
	if rps <= 0 {
		rps = 10
	}
	if burst <= 0 {
		burst = rps
	}
	return &Limiter{cache: cache, rps: rps, burst: burst}
}

func (l *Limiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		key := "rl:tb:" + ip + ":" + r.URL.Path
		allowed, retryAfter, err := l.cache.Allow(r.Context(), key, l.rps, l.burst, time.Now().UTC())
		if err != nil {
			next.ServeHTTP(w, r)
			return
		}
		if !allowed {
			secs := int(math.Ceil(retryAfter.Seconds()))
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate limited"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func clientIP(r *http.Request) string {
	xff := r.Header.Get("X-Forwarded-For")
	if xff != "" {
		parts := net.ParseIP(stringsTrim(stringsSplitComma(xff)))
		if parts != nil {
			return parts.String()
		}
		if xff != "" {
			return stringsTrim(stringsSplitComma(xff))
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func stringsSplitComma(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == ',' {
			return s[:i]
		}
	}
	return s
}

func stringsTrim(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t' || s[0] == '\n' || s[0] == '\r') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t' || s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}
