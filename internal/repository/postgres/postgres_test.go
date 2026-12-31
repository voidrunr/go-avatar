package postgres

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/voidrunr/go-avatar/internal/domain"
	"github.com/voidrunr/go-avatar/internal/resilience"
)

type fakeRunner struct {
	execErr   error
	execTag   pgconn.CommandTag
	queryRows *fakeRows
	queryErr  error
	row       *fakeRow
}

func (f *fakeRunner) Exec(_ context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	if f.execErr != nil {
		return pgconn.CommandTag{}, f.execErr
	}
	return f.execTag, nil
}

func (f *fakeRunner) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	return f.queryRows, nil
}

func (f *fakeRunner) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row {
	return f.row
}

type fakeRow struct {
	values []any
	err    error
}

func (r *fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(r.values) == 0 {
		return pgx.ErrNoRows
	}
	return scanValues(dest, r.values)
}

type fakeRows struct {
	rows []fakeRow
	idx  int
	err  error
}

func (r *fakeRows) Close()                                       { r.idx = len(r.rows) }
func (r *fakeRows) Err() error                                   { return r.err }
func (r *fakeRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *fakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}
func (r *fakeRows) Scan(dest ...any) error {
	return scanValues(dest, r.rows[r.idx-1].values)
}
func (r *fakeRows) Values() ([]any, error) {
	return r.rows[r.idx-1].values, nil
}
func (r *fakeRows) RawValues() [][]byte  { return nil }
func (r *fakeRows) Conn() *pgx.Conn      { return nil }
func (r *fakeRows) TypeMap() *pgtype.Map { return nil }

func scanValues(dest []any, values []any) error {
	if len(dest) != len(values) {
		return errors.New("scan value count mismatch")
	}
	for i, d := range dest {
		target := reflect.ValueOf(d)
		if target.Kind() != reflect.Pointer || target.IsNil() {
			return errors.New("scan destination must be a non-nil pointer")
		}
		value := reflect.ValueOf(values[i])
		if !value.IsValid() {
			target.Elem().Set(reflect.Zero(target.Elem().Type()))
			continue
		}
		if !value.Type().AssignableTo(target.Elem().Type()) {
			if !value.Type().ConvertibleTo(target.Elem().Type()) {
				return errors.New("scan value type mismatch")
			}
			value = value.Convert(target.Elem().Type())
		}
		target.Elem().Set(value)
	}
	return nil
}

func newTestStore(runner *fakeRunner) (*Store, context.Context) {
	return &Store{}, withRunner(context.Background(), runner)
}

func avatarValues() []any {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return []any{
		"a1", "u1", string(domain.AvatarStatusReady), "pic.png", "image/png", int64(10),
		"avatars/u1/a1/original.png", "avatars/u1/a1/processed.jpg", "", now, now,
	}
}

func outboxValues() []any {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return []any{"o1", "e1", "a1", "avatar.uploaded", []byte(`{"event_id":"e1"}`), "", "processing", 1, now, now}
}

func TestStoreUserOperations(t *testing.T) {
	t.Parallel()
	store, ctx := newTestStore(&fakeRunner{execTag: pgconn.NewCommandTag("INSERT 0 1")})
	user := domain.User{ID: "u1", Login: "alice", PasswordHash: "hash", CreatedAt: time.Now().UTC()}

	if err := store.CreateUser(ctx, user); err != nil {
		t.Fatalf("create user: %v", err)
	}

	store, ctx = newTestStore(&fakeRunner{execErr: &pgconn.PgError{Code: "23505"}})
	if err := store.CreateUser(ctx, user); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}

	now := time.Now().UTC()
	store, ctx = newTestStore(&fakeRunner{row: &fakeRow{values: []any{"u1", "alice", "hash", now}}})
	got, err := store.GetUserByLogin(ctx, "alice")
	if err != nil {
		t.Fatalf("get by login: %v", err)
	}
	if got.ID != "u1" || got.Login != "alice" {
		t.Fatalf("user=%+v", got)
	}

	store, ctx = newTestStore(&fakeRunner{row: &fakeRow{}})
	if _, err := store.GetUserByID(ctx, "missing"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestStoreAvatarOperations(t *testing.T) {
	t.Parallel()
	store, ctx := newTestStore(&fakeRunner{execTag: pgconn.NewCommandTag("INSERT 0 1")})
	if err := store.CreateAvatar(ctx, domain.Avatar{ID: "a1", UserID: "u1"}); err != nil {
		t.Fatalf("create avatar: %v", err)
	}

	store, ctx = newTestStore(&fakeRunner{row: &fakeRow{values: avatarValues()}})
	avatar, err := store.GetAvatarByID(ctx, "a1")
	if err != nil {
		t.Fatalf("get avatar: %v", err)
	}
	if avatar.ID != "a1" || avatar.Status != domain.AvatarStatusReady {
		t.Fatalf("avatar=%+v", avatar)
	}

	store, ctx = newTestStore(&fakeRunner{queryRows: &fakeRows{rows: []fakeRow{{values: avatarValues()}}}})
	list, err := store.ListAvatarsByUser(ctx, "u1")
	if err != nil {
		t.Fatalf("list avatars: %v", err)
	}
	if len(list) != 1 || list[0].ID != "a1" {
		t.Fatalf("list=%+v", list)
	}

	store, ctx = newTestStore(&fakeRunner{execTag: pgconn.NewCommandTag("UPDATE 1")})
	if err := store.UpdateAvatarStatus(ctx, "a1", domain.AvatarStatusReady, "key", ""); err != nil {
		t.Fatalf("update status: %v", err)
	}

	store, ctx = newTestStore(&fakeRunner{execTag: pgconn.NewCommandTag("UPDATE 0")})
	if err := store.UpdateAvatarStatus(ctx, "missing", domain.AvatarStatusReady, "", ""); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}

	store, ctx = newTestStore(&fakeRunner{execTag: pgconn.NewCommandTag("DELETE 1")})
	if err := store.DeleteAvatar(ctx, "a1", "u1"); err != nil {
		t.Fatalf("delete avatar: %v", err)
	}

	store, ctx = newTestStore(&fakeRunner{execTag: pgconn.NewCommandTag("DELETE 0"), row: &fakeRow{values: []any{"u2"}}})
	if err := store.DeleteAvatar(ctx, "a1", "u1"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}

	store, ctx = newTestStore(&fakeRunner{execTag: pgconn.NewCommandTag("DELETE 0"), row: &fakeRow{}})
	if err := store.DeleteAvatar(ctx, "missing", "u1"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestStoreOutboxOperations(t *testing.T) {
	t.Parallel()
	store, ctx := newTestStore(&fakeRunner{execTag: pgconn.NewCommandTag("INSERT 0 1")})
	if err := store.CreateOutboxEvent(ctx, domain.OutboxEvent{ID: "o1", EventID: "e1"}); err != nil {
		t.Fatalf("create outbox event: %v", err)
	}

	store, ctx = newTestStore(&fakeRunner{queryRows: &fakeRows{rows: []fakeRow{{values: outboxValues()}}}})
	events, err := store.ClaimOutboxPending(ctx, 10)
	if err != nil {
		t.Fatalf("claim outbox: %v", err)
	}
	if len(events) != 1 || events[0].EventID != "e1" {
		t.Fatalf("events=%+v", events)
	}

	store, ctx = newTestStore(&fakeRunner{execTag: pgconn.NewCommandTag("UPDATE 1")})
	if err := store.MarkOutboxSent(ctx, "o1"); err != nil {
		t.Fatalf("mark sent: %v", err)
	}
	store, ctx = newTestStore(&fakeRunner{execTag: pgconn.NewCommandTag("UPDATE 1")})
	if err := store.MarkOutboxFailed(ctx, "o1", time.Now()); err != nil {
		t.Fatalf("mark failed: %v", err)
	}

	store, ctx = newTestStore(&fakeRunner{row: &fakeRow{values: []any{true}}})
	processed, err := store.IsProcessedEvent(ctx, "e1")
	if err != nil || !processed {
		t.Fatalf("processed=%v err=%v", processed, err)
	}

	store, ctx = newTestStore(&fakeRunner{execTag: pgconn.NewCommandTag("INSERT 0 1")})
	inserted, err := store.MarkProcessedEvent(ctx, "e1")
	if err != nil || !inserted {
		t.Fatalf("inserted=%v err=%v", inserted, err)
	}
}

func TestNewRejectsInvalidDSN(t *testing.T) {
	t.Parallel()
	if _, err := New(context.Background(), "://bad"); err == nil {
		t.Fatal("expected DSN error")
	}
}

func TestIsDependencyError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "no rows", err: pgx.ErrNoRows, want: false},
		{name: "domain not found", err: domain.ErrNotFound, want: false},
		{name: "unique violation", err: &pgconn.PgError{Code: "23505"}, want: false},
		{name: "syntax error", err: &pgconn.PgError{Code: "42601"}, want: false},
		{name: "query canceled", err: &pgconn.PgError{Code: "57014"}, want: false},
		{name: "connection error", err: &pgconn.PgError{Code: "08006"}, want: true},
		{name: "insufficient resources", err: &pgconn.PgError{Code: "53300"}, want: true},
		{name: "admin shutdown", err: &pgconn.PgError{Code: "57P01"}, want: true},
		{name: "system error", err: &pgconn.PgError{Code: "58000"}, want: true},
		{name: "unknown error", err: errors.New("dial failed"), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := isDependencyError(tt.err); got != tt.want {
				t.Fatalf("isDependencyError(%v)=%v want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestStoreCompleteClassification(t *testing.T) {
	t.Parallel()
	store := &Store{breaker: resilience.New(resilience.Config{MaxFailures: 1, OpenTimeout: time.Hour})}
	permit, err := store.breaker.Allow()
	if err != nil {
		t.Fatalf("allow: %v", err)
	}
	store.complete(context.Background(), permit, &pgconn.PgError{Code: "23505"})
	if store.breaker.State() != resilience.StateClosed {
		t.Fatalf("constraint error opened breaker: %v", store.breaker.State())
	}

	permit, err = store.breaker.Allow()
	if err != nil {
		t.Fatalf("allow: %v", err)
	}
	store.complete(context.Background(), permit, &pgconn.PgError{Code: "08006"})
	if store.breaker.State() != resilience.StateOpen {
		t.Fatalf("connection error did not open breaker: %v", store.breaker.State())
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	store = &Store{breaker: resilience.New(resilience.Config{MaxFailures: 1, OpenTimeout: time.Hour})}
	permit, err = store.breaker.Allow()
	if err != nil {
		t.Fatalf("allow: %v", err)
	}
	store.complete(canceled, permit, context.Canceled)
	if store.breaker.State() != resilience.StateClosed {
		t.Fatalf("canceled call opened breaker: %v", store.breaker.State())
	}
}

type fakeTx struct {
	pgx.Tx
}

func TestRunnerInsideTransactionBypassesBreaker(t *testing.T) {
	t.Parallel()
	store := &Store{breaker: resilience.New(resilience.Config{MaxFailures: 1, OpenTimeout: time.Hour})}
	tx := &fakeTx{}
	ctx := context.WithValue(context.Background(), ctxKey{}, pgx.Tx(tx))
	got := store.runner(ctx)
	if got != tx {
		t.Fatalf("runner inside tx = %T, want raw tx", got)
	}
	if _, ok := store.runner(context.Background()).(breakerRunner); !ok {
		t.Fatalf("runner outside tx = %T, want breakerRunner", store.runner(context.Background()))
	}
}
