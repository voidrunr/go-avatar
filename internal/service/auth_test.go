package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/voidrunr/go-avatar/internal/domain"
)

type fakeUserRepo struct {
	users map[string]domain.User
}

func newFakeUserRepo() *fakeUserRepo { return &fakeUserRepo{users: map[string]domain.User{}} }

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

func TestAuthRegisterLogin(t *testing.T) {
	svc := NewAuthService(newFakeUserRepo(), "secret", time.Hour)
	user, token, err := svc.Register(context.Background(), "alice", "password123")
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if user.ID == "" || token == "" {
		t.Fatalf("user=%+v token empty=%v", user, token == "")
	}
	userID, err := svc.ParseToken(token)
	if err != nil {
		t.Fatalf("parse token: %v", err)
	}
	if userID != user.ID {
		t.Fatalf("user id=%s token id=%s", user.ID, userID)
	}

	loggedIn, token2, err := svc.Login(context.Background(), "alice", "password123")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if loggedIn.ID != user.ID || token2 == "" {
		t.Fatalf("login user=%+v empty token=%v", loggedIn, token2 == "")
	}
	current, err := svc.GetUser(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	if current.Login != "alice" {
		t.Fatalf("login=%s", current.Login)
	}
}

func TestAuthRegisterConflict(t *testing.T) {
	svc := NewAuthService(newFakeUserRepo(), "secret", time.Hour)
	_, _, err := svc.Register(context.Background(), "alice", "password123")
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	_, _, err = svc.Register(context.Background(), "alice", "password123")
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
}

func TestAuthLoginBadPassword(t *testing.T) {
	svc := NewAuthService(newFakeUserRepo(), "secret", time.Hour)
	_, _, _ = svc.Register(context.Background(), "alice", "password123")
	_, _, err := svc.Login(context.Background(), "alice", "wrong")
	if !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected unauthorized, got %v", err)
	}
}

func TestAuthInvalidToken(t *testing.T) {
	svc := NewAuthService(newFakeUserRepo(), "secret", time.Hour)
	_, err := svc.ParseToken("not-a-token")
	if !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected unauthorized, got %v", err)
	}
	_, err = svc.GetUser(context.Background(), "missing")
	if !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected unauthorized for missing user, got %v", err)
	}
}
