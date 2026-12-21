package httptransport_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/voidrunr/go-avatar/internal/domain"
	"github.com/voidrunr/go-avatar/internal/service"
	httptransport "github.com/voidrunr/go-avatar/internal/transport/http"
)

type fakeUserRepo struct {
	users map[string]domain.User
}

func newFakeUserRepo() *fakeUserRepo {
	return &fakeUserRepo{users: map[string]domain.User{}}
}

func (f *fakeUserRepo) CreateUser(_ context.Context, user domain.User) error {
	if _, ok := f.users[user.Login]; ok {
		return domain.ErrConflict
	}
	f.users[user.Login] = user
	return nil
}

func (f *fakeUserRepo) GetUserByLogin(_ context.Context, login string) (domain.User, error) {
	u, ok := f.users[login]
	if !ok {
		return domain.User{}, domain.ErrNotFound
	}
	return u, nil
}

func (f *fakeUserRepo) GetUserByID(_ context.Context, id string) (domain.User, error) {
	for _, u := range f.users {
		if u.ID == id {
			return u, nil
		}
	}
	return domain.User{}, domain.ErrNotFound
}

type fakeAvatarRepo struct {
	items       map[string]domain.Avatar
	shareTokens map[string]string
}

func newFakeAvatarRepo() *fakeAvatarRepo {
	return &fakeAvatarRepo{items: map[string]domain.Avatar{}, shareTokens: map[string]string{}}
}

func (f *fakeAvatarRepo) CreateAvatar(_ context.Context, a domain.Avatar) error {
	f.items[a.ID] = a
	return nil
}

func (f *fakeAvatarRepo) GetAvatarByID(_ context.Context, id string) (domain.Avatar, error) {
	a, ok := f.items[id]
	if !ok {
		return domain.Avatar{}, domain.ErrNotFound
	}
	return a, nil
}

func (f *fakeAvatarRepo) ListAvatarsByUser(_ context.Context, userID string) ([]domain.Avatar, error) {
	var out []domain.Avatar
	for _, a := range f.items {
		if a.UserID == userID {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *fakeAvatarRepo) UpdateAvatarStatus(_ context.Context, id string, status domain.AvatarStatus, processedKey, errMsg string) error {
	a, ok := f.items[id]
	if !ok {
		return domain.ErrNotFound
	}
	a.Status = status
	a.ProcessedKey = processedKey
	a.Error = errMsg
	a.UpdatedAt = time.Now().UTC()
	f.items[id] = a
	return nil
}

func (f *fakeAvatarRepo) DeleteAvatar(_ context.Context, id, userID string) error {
	a, ok := f.items[id]
	if !ok {
		return domain.ErrNotFound
	}
	if a.UserID != userID {
		return domain.ErrForbidden
	}
	delete(f.items, id)
	delete(f.shareTokens, id)
	return nil
}

func (f *fakeAvatarRepo) EnsureAvatarShareToken(_ context.Context, id, userID, newToken string) (string, error) {
	a, ok := f.items[id]
	if !ok {
		return "", domain.ErrNotFound
	}
	if a.UserID != userID {
		return "", domain.ErrForbidden
	}
	if token, ok := f.shareTokens[id]; ok {
		return token, nil
	}
	f.shareTokens[id] = newToken
	return newToken, nil
}

func (f *fakeAvatarRepo) RevokeAvatarShareToken(_ context.Context, id, userID string) error {
	a, ok := f.items[id]
	if !ok {
		return domain.ErrNotFound
	}
	if a.UserID != userID {
		return domain.ErrForbidden
	}
	delete(f.shareTokens, id)
	return nil
}

func (f *fakeAvatarRepo) GetAvatarByShareToken(_ context.Context, token string) (domain.Avatar, error) {
	if token == "" {
		return domain.Avatar{}, domain.ErrNotFound
	}
	for id, shareToken := range f.shareTokens {
		if shareToken == token {
			if a, ok := f.items[id]; ok {
				return a, nil
			}
		}
	}
	return domain.Avatar{}, domain.ErrNotFound
}

type fakeOutbox struct {
	events []domain.OutboxEvent
}

func (f *fakeOutbox) CreateOutboxEvent(_ context.Context, e domain.OutboxEvent) error {
	f.events = append(f.events, e)
	return nil
}

type fakeStore struct {
	objects map[string][]byte
	types   map[string]string
}

func newFakeStore() *fakeStore {
	return &fakeStore{objects: map[string][]byte{}, types: map[string]string{}}
}

func (s *fakeStore) Put(_ context.Context, key, contentType string, data []byte) error {
	s.objects[key] = append([]byte(nil), data...)
	if s.types != nil {
		s.types[key] = contentType
	}
	return nil
}

func (s *fakeStore) Get(_ context.Context, key string) ([]byte, string, error) {
	b, ok := s.objects[key]
	if !ok {
		return nil, "", domain.ErrNotFound
	}
	ct := "image/png"
	if s.types != nil && s.types[key] != "" {
		ct = s.types[key]
	}
	return append([]byte(nil), b...), ct, nil
}

func (s *fakeStore) Delete(_ context.Context, key string) error {
	delete(s.objects, key)
	return nil
}

type fakeCache struct {
	data map[string][]byte
}

func newFakeCache() *fakeCache {
	return &fakeCache{data: map[string][]byte{}}
}

func (c *fakeCache) Get(_ context.Context, key string) ([]byte, bool, error) {
	b, ok := c.data[key]
	appendCopy := append([]byte(nil), b...)
	return appendCopy, ok, nil
}

func (c *fakeCache) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	c.data[key] = append([]byte(nil), value...)
	return nil
}

func (c *fakeCache) Delete(_ context.Context, key string) error {
	delete(c.data, key)
	return nil
}

type fakeTx struct{}

func (fakeTx) WithinTx(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type testEnv struct {
	handler http.Handler
	avatars *fakeAvatarRepo
	store   *fakeStore
}

func newTestHandler() http.Handler {
	return newTestHandlerWithCookie(false, time.Hour)
}

func newTestHandlerWithCookie(secure bool, ttl time.Duration) http.Handler {
	return newTestEnv(secure, ttl).handler
}

func newTestEnv(secure bool, ttl time.Duration) testEnv {
	users := newFakeUserRepo()
	avatars := newFakeAvatarRepo()
	store := newFakeStore()
	cache := newFakeCache()
	auth := service.NewAuthService(users, "test-secret", ttl)
	avatarSvc := service.NewAvatarService(avatars, &fakeOutbox{}, store, cache, fakeTx{})
	handler := httptransport.New(auth, avatarSvc, discardLogger(), 5<<20, nil, secure, ttl, nil).Routes()
	return testEnv{handler: handler, avatars: avatars, store: store}
}

func request(t *testing.T, h http.Handler, method, target, token string, body io.Reader, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, body)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: "avatar_token", Value: token})
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func register(t *testing.T, h http.Handler, login string) string {
	t.Helper()
	body := strings.NewReader(`{"login":"` + login + `","password":"password123"}`)
	rec := request(t, h, http.MethodPost, "/api/user/register", "", body, "application/json")
	if rec.Code != http.StatusCreated {
		t.Fatalf("register status=%d body=%s", rec.Code, rec.Body.String())
	}
	var user domain.User
	if err := json.Unmarshal(rec.Body.Bytes(), &user); err != nil {
		t.Fatal(err)
	}
	if user.ID == "" || user.Login != login {
		t.Fatalf("user=%+v", user)
	}
	if strings.Contains(rec.Body.String(), `"token"`) {
		t.Fatalf("token leaked in body: %s", rec.Body.String())
	}
	cookie := responseCookie(t, rec, "avatar_token")
	assertAuthCookie(t, cookie, false, time.Hour)
	if cookie.Value == "" {
		t.Fatal("empty cookie token")
	}
	return cookie.Value
}

func responseCookie(t *testing.T, rec *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == name {
			return cookie
		}
	}
	t.Fatalf("cookie %q missing; Set-Cookie=%v", name, rec.Header().Values("Set-Cookie"))
	return nil
}

func assertAuthCookie(t *testing.T, cookie *http.Cookie, secure bool, ttl time.Duration) {
	t.Helper()
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/api" || cookie.Secure != secure || cookie.Domain != "" {
		t.Fatalf("unexpected cookie attributes: %+v", cookie)
	}
	if cookie.MaxAge != int(ttl.Seconds()) {
		t.Fatalf("cookie max-age=%d want=%d", cookie.MaxAge, int(ttl.Seconds()))
	}
}

func makePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 30), G: uint8(y * 30), B: 120, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func uploadBody(t *testing.T, name string, data []byte, contentType string) *multipartBody {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("avatar", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteField("content_type", contentType); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &multipartBody{buf: &buf, boundary: w.Boundary()}
}

type multipartBody struct {
	buf      *bytes.Buffer
	boundary string
}

func (b *multipartBody) Read(p []byte) (int, error) { return b.buf.Read(p) }
func (b *multipartBody) ContentType() string {
	return "multipart/form-data; boundary=" + b.boundary
}

func TestHealthzReadyzAndUnauthorized(t *testing.T) {
	t.Parallel()
	users := newFakeUserRepo()
	avatars := newFakeAvatarRepo()
	store := newFakeStore()
	cache := newFakeCache()
	auth := service.NewAuthService(users, "test-secret", time.Hour)
	avatarSvc := service.NewAvatarService(avatars, &fakeOutbox{}, store, cache, fakeTx{})
	var readyErr error
	ready := func(context.Context) error { return readyErr }
	h := httptransport.New(auth, avatarSvc, discardLogger(), 5<<20, nil, false, time.Hour, ready)
	routes := h.Routes()

	rec := request(t, routes, http.MethodGet, "/healthz", "", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz status=%d", rec.Code)
	}
	rec = request(t, routes, http.MethodGet, "/readyz", "", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("readyz status=%d", rec.Code)
	}
	readyErr = errors.New("db down")
	rec = request(t, routes, http.MethodGet, "/readyz", "", nil, "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz unavailable status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = request(t, routes, http.MethodGet, "/healthz", "", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("healthz should stay ok status=%d", rec.Code)
	}

	rec = request(t, routes, http.MethodGet, "/api/avatars", "", nil, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status=%d", rec.Code)
	}
	rec = request(t, routes, http.MethodGet, "/api/user/me", "", nil, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("me unauthorized status=%d", rec.Code)
	}
	rec = request(t, routes, http.MethodGet, "/api/avatars", "bad-token", nil, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token status=%d", rec.Code)
	}

	token := register(t, routes, "bearer")
	req := httptest.NewRequest(http.MethodGet, "/api/avatars", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	routes.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bearer-only status=%d", rec.Code)
	}
}

func TestCookieSecureAndCustomTTL(t *testing.T) {
	t.Parallel()
	h := newTestHandlerWithCookie(true, 2*time.Hour)
	rec := request(t, h, http.MethodPost, "/api/user/register", "", strings.NewReader(`{"login":"secure","password":"password123"}`), "application/json")
	if rec.Code != http.StatusCreated {
		t.Fatalf("register status=%d body=%s", rec.Code, rec.Body.String())
	}
	cookie := responseCookie(t, rec, "avatar_token")
	assertAuthCookie(t, cookie, true, 2*time.Hour)
}

func TestLogoutClearsCookie(t *testing.T) {
	t.Parallel()
	h := newTestHandler()
	token := register(t, h, "leaver")

	rec := request(t, h, http.MethodPost, "/api/user/logout", token, nil, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout status=%d body=%s", rec.Code, rec.Body.String())
	}
	cookie := responseCookie(t, rec, "avatar_token")
	if cookie.Value != "" || cookie.MaxAge >= 0 || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/api" {
		t.Fatalf("unexpected cleared cookie: %+v", cookie)
	}
	rec = request(t, h, http.MethodGet, "/api/user/me", "", nil, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("me after logout status=%d", rec.Code)
	}
}

func TestRegisterLoginAndAvatarFlow(t *testing.T) {
	t.Parallel()
	h := newTestHandler()
	token := register(t, h, "alice")

	loginRec := request(t, h, http.MethodPost, "/api/user/login", "", strings.NewReader(`{"login":"alice","password":"password123"}`), "application/json")
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login status=%d body=%s", loginRec.Code, loginRec.Body.String())
	}
	if strings.Contains(loginRec.Body.String(), `"token"`) {
		t.Fatalf("token leaked in login body: %s", loginRec.Body.String())
	}
	var loggedIn domain.User
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loggedIn); err != nil {
		t.Fatal(err)
	}
	if loggedIn.Login != "alice" {
		t.Fatalf("logged in user=%+v", loggedIn)
	}
	loginCookie := responseCookie(t, loginRec, "avatar_token")
	assertAuthCookie(t, loginCookie, false, time.Hour)
	token = loginCookie.Value

	rec := request(t, h, http.MethodGet, "/api/user/me", token, nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("me status=%d body=%s", rec.Code, rec.Body.String())
	}
	var me domain.User
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatal(err)
	}
	if me.ID != loggedIn.ID || me.Login != "alice" {
		t.Fatalf("me=%+v", me)
	}

	body := uploadBody(t, "pic.png", makePNG(t), "image/png")
	rec = request(t, h, http.MethodPost, "/api/avatars", token, body, body.ContentType())
	if rec.Code != http.StatusAccepted {
		t.Fatalf("upload status=%d body=%s", rec.Code, rec.Body.String())
	}
	var avatar domain.Avatar
	if err := json.Unmarshal(rec.Body.Bytes(), &avatar); err != nil {
		t.Fatal(err)
	}
	if avatar.ID == "" || avatar.Status != domain.AvatarStatusPending {
		t.Fatalf("avatar=%+v", avatar)
	}

	rec = request(t, h, http.MethodGet, "/api/avatars", token, nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list status=%d", rec.Code)
	}
	var list []domain.Avatar
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("list length=%d", len(list))
	}

	rec = request(t, h, http.MethodGet, "/api/avatars/"+avatar.ID, token, nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get status=%d", rec.Code)
	}

	rec = request(t, h, http.MethodGet, "/api/avatars/"+avatar.ID+"/content", token, nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("content status=%d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("content type=%s", ct)
	}
	if rec.Body.Len() == 0 {
		t.Fatal("empty content")
	}

	rec = request(t, h, http.MethodDelete, "/api/avatars/"+avatar.ID, token, nil, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete status=%d", rec.Code)
	}
	rec = request(t, h, http.MethodGet, "/api/avatars/"+avatar.ID, token, nil, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get after delete status=%d", rec.Code)
	}
}

func TestHandlerErrorMapping(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		method      string
		target      string
		token       string
		body        io.Reader
		contentType string
		want        int
	}{
		{
			name:        "invalid json",
			method:      http.MethodPost,
			target:      "/api/user/register",
			body:        strings.NewReader("{"),
			contentType: "application/json",
			want:        http.StatusBadRequest,
		},
		{
			name:        "unsupported media type",
			method:      http.MethodPost,
			target:      "/api/avatars",
			token:       "registered-in-test",
			body:        strings.NewReader("hello"),
			contentType: "text/plain",
			want:        http.StatusBadRequest,
		},
		{
			name:   "not found",
			method: http.MethodGet,
			target: "/api/avatars/missing",
			token:  "registered-in-test",
			want:   http.StatusNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newTestHandler()
			token := tt.token
			if token == "registered-in-test" {
				token = register(t, h, "bob")
			}
			var body io.Reader
			if tt.body != nil {
				body = tt.body
			}
			rec := request(t, h, tt.method, tt.target, token, body, tt.contentType)
			if rec.Code != tt.want {
				t.Fatalf("status=%d want=%d body=%s", rec.Code, tt.want, rec.Body.String())
			}
		})
	}
}

func TestForbiddenAvatarAccess(t *testing.T) {
	t.Parallel()
	h := newTestHandler()
	ownerToken := register(t, h, "owner")
	otherToken := register(t, h, "other")
	body := uploadBody(t, "pic.png", makePNG(t), "image/png")
	rec := request(t, h, http.MethodPost, "/api/avatars", ownerToken, body, body.ContentType())
	if rec.Code != http.StatusAccepted {
		t.Fatalf("upload status=%d", rec.Code)
	}
	var avatar domain.Avatar
	if err := json.Unmarshal(rec.Body.Bytes(), &avatar); err != nil {
		t.Fatal(err)
	}
	rec = request(t, h, http.MethodGet, "/api/avatars/"+avatar.ID, otherToken, nil, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status=%d", rec.Code)
	}
}

func TestAvatarOriginalHTTP(t *testing.T) {
	env := newTestEnv(false, time.Hour)
	token := register(t, env.handler, "alice")
	original := makePNG(t)
	body := uploadBody(t, "pic.png", original, "image/png")
	rec := request(t, env.handler, http.MethodPost, "/api/avatars", token, body, body.ContentType())
	if rec.Code != http.StatusAccepted {
		t.Fatalf("upload status=%d body=%s", rec.Code, rec.Body.String())
	}
	var avatar domain.Avatar
	if err := json.Unmarshal(rec.Body.Bytes(), &avatar); err != nil {
		t.Fatal(err)
	}

	rec = request(t, env.handler, http.MethodGet, "/api/avatars/"+avatar.ID+"/original", token, nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("original status=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("content type=%s", ct)
	}
	if !bytes.Equal(rec.Body.Bytes(), original) {
		t.Fatal("original bytes mismatch")
	}

	processed := []byte{0xff, 0xd8, 0xff, 0x00, 0x02}
	if err := env.store.Put(context.Background(), "avatars/processed/"+avatar.ID+".jpg", "image/jpeg", processed); err != nil {
		t.Fatal(err)
	}
	if err := env.avatars.UpdateAvatarStatus(context.Background(), avatar.ID, domain.AvatarStatusReady, "avatars/processed/"+avatar.ID+".jpg", ""); err != nil {
		t.Fatal(err)
	}

	rec = request(t, env.handler, http.MethodGet, "/api/avatars/"+avatar.ID+"/content", token, nil, "")
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), processed) {
		t.Fatalf("processed content status=%d", rec.Code)
	}
	rec = request(t, env.handler, http.MethodGet, "/api/avatars/"+avatar.ID+"/original", token, nil, "")
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), original) {
		t.Fatalf("original after ready status=%d", rec.Code)
	}

	other := register(t, env.handler, "bob")
	rec = request(t, env.handler, http.MethodGet, "/api/avatars/"+avatar.ID+"/original", other, nil, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("other original status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = request(t, env.handler, http.MethodGet, "/api/avatars/missing/original", token, nil, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing original status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAvatarShareHTTP(t *testing.T) {
	t.Parallel()
	env := newTestEnv(false, time.Hour)
	h := env.handler
	ownerToken := register(t, h, "share-owner")
	otherToken := register(t, h, "share-other")

	body := uploadBody(t, "pic.png", makePNG(t), "image/png")
	rec := request(t, h, http.MethodPost, "/api/avatars", ownerToken, body, body.ContentType())
	if rec.Code != http.StatusAccepted {
		t.Fatalf("upload status=%d body=%s", rec.Code, rec.Body.String())
	}
	var avatar domain.Avatar
	if err := json.Unmarshal(rec.Body.Bytes(), &avatar); err != nil {
		t.Fatal(err)
	}
	shareTarget := "/api/avatars/" + avatar.ID + "/share"

	rec = request(t, h, http.MethodPost, shareTarget, "", nil, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("share without auth status=%d", rec.Code)
	}
	rec = request(t, h, http.MethodPost, shareTarget, otherToken, nil, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("share by other status=%d", rec.Code)
	}
	rec = request(t, h, http.MethodPost, shareTarget, ownerToken, nil, "")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "avatar not ready") {
		t.Fatalf("share pending status=%d body=%s", rec.Code, rec.Body.String())
	}

	const processedKey = "avatars/share/processed.jpg"
	processed := []byte("processed-jpeg-bytes")
	if err := env.store.Put(context.Background(), processedKey, "image/jpeg", processed); err != nil {
		t.Fatal(err)
	}
	if err := env.avatars.UpdateAvatarStatus(context.Background(), avatar.ID, domain.AvatarStatusReady, processedKey, ""); err != nil {
		t.Fatal(err)
	}

	rec = request(t, h, http.MethodPost, shareTarget, ownerToken, nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("share status=%d body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("share cache-control=%q", got)
	}
	var share struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &share); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(share.Path, "/api/share/avatars/") {
		t.Fatalf("share path=%q", share.Path)
	}
	token := strings.TrimPrefix(share.Path, "/api/share/avatars/")
	if len(token) != 43 {
		t.Fatalf("token length=%d", len(token))
	}

	rec = request(t, h, http.MethodPost, shareTarget, ownerToken, nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("reshare status=%d body=%s", rec.Code, rec.Body.String())
	}
	var shareAgain struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &shareAgain); err != nil {
		t.Fatal(err)
	}
	if shareAgain.Path != share.Path {
		t.Fatalf("share not idempotent: %q != %q", share.Path, shareAgain.Path)
	}

	rec = request(t, h, http.MethodGet, share.Path, "", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("public share status=%d body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("public share content type=%q", ct)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("public share cache-control=%q", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), processed) {
		t.Fatalf("public share body=%q", rec.Body.Bytes())
	}

	rec = request(t, h, http.MethodGet, "/api/avatars", ownerToken, nil, "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), token) {
		t.Fatalf("list status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = request(t, h, http.MethodGet, "/api/share/avatars/unknown", "", nil, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown share status=%d", rec.Code)
	}

	rec = request(t, h, http.MethodDelete, shareTarget, "", nil, "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoke without auth status=%d", rec.Code)
	}
	rec = request(t, h, http.MethodDelete, shareTarget, otherToken, nil, "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("revoke by other status=%d", rec.Code)
	}
	rec = request(t, h, http.MethodDelete, shareTarget, ownerToken, nil, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("revoke status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = request(t, h, http.MethodGet, share.Path, "", nil, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("revoked share status=%d", rec.Code)
	}

	rec = request(t, h, http.MethodPost, shareTarget, ownerToken, nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("share after revoke status=%d body=%s", rec.Code, rec.Body.String())
	}
	var newShare struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &newShare); err != nil {
		t.Fatal(err)
	}
	if newShare.Path == share.Path {
		t.Fatal("expected new share path after revoke")
	}

	rec = request(t, h, http.MethodDelete, "/api/avatars/"+avatar.ID, ownerToken, nil, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete avatar status=%d", rec.Code)
	}
	rec = request(t, h, http.MethodGet, newShare.Path, "", nil, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("share after delete status=%d", rec.Code)
	}
}
