package httptransport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/voidrunr/go-avatar/internal/domain"
	"github.com/voidrunr/go-avatar/internal/service"
	"github.com/voidrunr/go-avatar/internal/telemetry"
)

const (
	authCookieName = "avatar_token"
	authCookiePath = "/api"
)

type Handler struct {
	auth         *service.AuthService
	avatars      *service.AvatarService
	log          *slog.Logger
	maxUpload    int64
	rateLimit    func(http.Handler) http.Handler
	cookieSecure bool
	cookieTTL    time.Duration
	ready        func(context.Context) error
}

func New(auth *service.AuthService, avatars *service.AvatarService, log *slog.Logger, maxUpload int64, rl func(http.Handler) http.Handler, cookieSecure bool, cookieTTL time.Duration, ready func(context.Context) error) *Handler {
	if maxUpload <= 0 {
		maxUpload = 5 << 20
	}
	if rl == nil {
		rl = func(next http.Handler) http.Handler { return next }
	}
	if cookieTTL <= 0 {
		cookieTTL = 24 * time.Hour
	}
	if ready == nil {
		ready = func(context.Context) error { return nil }
	}
	return &Handler{auth: auth, avatars: avatars, log: log, maxUpload: maxUpload, rateLimit: rl, cookieSecure: cookieSecure, cookieTTL: cookieTTL, ready: ready}
}

type ctxUserIDKey struct{}

func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", h.healthz)
	mux.HandleFunc("GET /readyz", h.readyz)
	mux.Handle("POST /api/user/register", h.rateLimit(http.HandlerFunc(h.register)))
	mux.Handle("POST /api/user/login", h.rateLimit(http.HandlerFunc(h.login)))
	mux.Handle("GET /api/user/me", h.authMiddleware(http.HandlerFunc(h.me)))
	mux.HandleFunc("POST /api/user/logout", h.logout)
	mux.Handle("POST /api/avatars", h.rateLimit(h.authMiddleware(http.HandlerFunc(h.uploadAvatar))))
	mux.Handle("GET /api/avatars", h.authMiddleware(http.HandlerFunc(h.listAvatars)))
	mux.Handle("GET /api/avatars/{id}", h.authMiddleware(http.HandlerFunc(h.getAvatar)))
	mux.Handle("GET /api/avatars/{id}/content", h.authMiddleware(http.HandlerFunc(h.getAvatarContent)))
	mux.Handle("GET /api/avatars/{id}/original", h.authMiddleware(http.HandlerFunc(h.getOriginalAvatarContent)))
	mux.Handle("DELETE /api/avatars/{id}", h.authMiddleware(http.HandlerFunc(h.deleteAvatar)))
	mux.Handle("POST /api/avatars/{id}/share", h.authMiddleware(http.HandlerFunc(h.shareAvatar)))
	mux.Handle("DELETE /api/avatars/{id}/share", h.authMiddleware(http.HandlerFunc(h.revokeAvatarShare)))
	mux.HandleFunc("GET /api/share/avatars/{token}", h.getSharedAvatarContent)
	return h.logging(mux)
}

func (h *Handler) healthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) readyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := h.ready(ctx); err != nil {
		h.log.DebugContext(r.Context(), "readyz failed", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type credentialsRequest struct {
	Login    string `json:"login"`
	Password string `json:"password"`
}

func (h *Handler) register(w http.ResponseWriter, r *http.Request) {
	var req credentialsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeError(w, r, domain.ErrInvalidInput)
		return
	}
	user, token, err := h.auth.Register(r.Context(), req.Login, req.Password)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	h.setAuthCookie(w, token)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, user)
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	var req credentialsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeError(w, r, domain.ErrInvalidInput)
		return
	}
	user, token, err := h.auth.Login(r.Context(), req.Login, req.Password)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	h.setAuthCookie(w, token)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, user)
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	user, err := h.auth.GetUser(r.Context(), userIDFromContext(r.Context()))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, user)
}

func (h *Handler) logout(w http.ResponseWriter, _ *http.Request) {
	h.clearAuthCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) uploadAvatar(w http.ResponseWriter, r *http.Request) {
	userID := userIDFromContext(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, h.maxUpload)
	if err := r.ParseMultipartForm(h.maxUpload); err != nil {
		h.writeError(w, r, domain.ErrInvalidInput)
		return
	}
	file, header, err := r.FormFile("avatar")
	if err != nil {
		file, header, err = r.FormFile("file")
	}
	if err != nil {
		h.writeError(w, r, domain.ErrInvalidInput)
		return
	}
	defer func() { _ = file.Close() }()

	ct := header.Header.Get("Content-Type")
	avatar, err := h.avatars.Upload(r.Context(), userID, header.Filename, ct, file, h.maxUpload)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, avatar)
}

func (h *Handler) listAvatars(w http.ResponseWriter, r *http.Request) {
	list, err := h.avatars.List(r.Context(), userIDFromContext(r.Context()))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (h *Handler) getAvatar(w http.ResponseWriter, r *http.Request) {
	a, err := h.avatars.Get(r.Context(), userIDFromContext(r.Context()), r.PathValue("id"))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, a)
}

func (h *Handler) getAvatarContent(w http.ResponseWriter, r *http.Request) {
	b, ct, err := h.avatars.GetContent(r.Context(), userIDFromContext(r.Context()), r.PathValue("id"))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Header().Set("Cache-Control", "private, max-age=60")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func (h *Handler) getOriginalAvatarContent(w http.ResponseWriter, r *http.Request) {
	b, ct, err := h.avatars.GetOriginalContent(r.Context(), userIDFromContext(r.Context()), r.PathValue("id"))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Header().Set("Cache-Control", "private, max-age=60")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func (h *Handler) deleteAvatar(w http.ResponseWriter, r *http.Request) {
	if err := h.avatars.Delete(r.Context(), userIDFromContext(r.Context()), r.PathValue("id")); err != nil {
		h.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type shareLinkResponse struct {
	Path string `json:"path"`
}

func (h *Handler) shareAvatar(w http.ResponseWriter, r *http.Request) {
	path, err := h.avatars.Share(r.Context(), userIDFromContext(r.Context()), r.PathValue("id"))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, shareLinkResponse{Path: path})
}

func (h *Handler) revokeAvatarShare(w http.ResponseWriter, r *http.Request) {
	if err := h.avatars.RevokeShare(r.Context(), userIDFromContext(r.Context()), r.PathValue("id")); err != nil {
		h.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) getSharedAvatarContent(w http.ResponseWriter, r *http.Request) {
	b, ct, err := h.avatars.GetSharedContent(r.Context(), r.PathValue("token"))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func (h *Handler) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(authCookieName)
		if err != nil || cookie.Value == "" {
			h.writeError(w, r, domain.ErrUnauthorized)
			return
		}
		userID, err := h.auth.ParseToken(cookie.Value)
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxUserIDKey{}, userID)))
	})
}

func (h *Handler) setAuthCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    token,
		Path:     authCookiePath,
		Expires:  time.Now().Add(h.cookieTTL).UTC(),
		MaxAge:   int(h.cookieTTL.Seconds()),
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) clearAuthCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    "",
		Path:     authCookiePath,
		Expires:  time.Unix(1, 0).UTC(),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		next.ServeHTTP(sw, r)
		h.log.InfoContext(r.Context(), "http request", "method", r.Method, "route", telemetry.RouteLabel(r), "status", sw.status, "duration_ms", time.Since(start).Milliseconds())
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (sw *statusWriter) WriteHeader(code int) {
	sw.status = code
	sw.ResponseWriter.WriteHeader(code)
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	msg := "internal error"
	switch {
	case errors.Is(err, domain.ErrInvalidInput):
		status = http.StatusBadRequest
		msg = "invalid input"
	case errors.Is(err, domain.ErrUnauthorized):
		status = http.StatusUnauthorized
		msg = "unauthorized"
	case errors.Is(err, domain.ErrForbidden):
		status = http.StatusForbidden
		msg = "forbidden"
	case errors.Is(err, domain.ErrNotFound):
		status = http.StatusNotFound
		msg = "not found"
	case errors.Is(err, domain.ErrConflict):
		status = http.StatusConflict
		msg = "conflict"
	case errors.Is(err, domain.ErrAvatarNotReady):
		status = http.StatusConflict
		msg = "avatar not ready"
	case errors.Is(err, domain.ErrUnsupportedMedia):
		status = http.StatusUnsupportedMediaType
		msg = "unsupported media type"
	case errors.Is(err, domain.ErrRateLimited):
		status = http.StatusTooManyRequests
		msg = "rate limited"
	default:
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			status = http.StatusRequestEntityTooLarge
			msg = "file too large"
		} else {
			h.log.ErrorContext(r.Context(), "request error", "status", status, "method", r.Method, "route", telemetry.RouteLabel(r), "err", err)
		}
	}
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func userIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(ctxUserIDKey{}).(string)
	return v
}

var _ = io.Discard
