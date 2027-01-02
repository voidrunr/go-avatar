package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/exaring/otelpgx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/voidrunr/go-avatar/internal/domain"
	"github.com/voidrunr/go-avatar/internal/resilience"
)

type Store struct {
	Pool    *pgxpool.Pool
	breaker *resilience.Breaker
}

type ctxKey struct{}
type runnerKey struct{}

func withRunner(ctx context.Context, runner txRunner) context.Context {
	return context.WithValue(ctx, runnerKey{}, runner)
}

func New(ctx context.Context, dsn string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse dsn: %w", err)
	}
	cfg.ConnConfig.Tracer = otelpgx.NewTracer()
	cfg.MaxConns = 10
	cfg.MinConns = 1
	cfg.MaxConnLifetime = 30 * time.Minute
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect db: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping db: %w", err)
	}
	return &Store{Pool: pool, breaker: resilience.New(resilience.Config{Name: "postgres"})}, nil
}

func (s *Store) Close() { s.Pool.Close() }

func isDependencyError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) ||
		errors.Is(err, pgx.ErrNoRows) ||
		errors.Is(err, domain.ErrNotFound) ||
		errors.Is(err, domain.ErrUnauthorized) ||
		errors.Is(err, domain.ErrForbidden) ||
		errors.Is(err, domain.ErrConflict) ||
		errors.Is(err, domain.ErrInvalidInput) ||
		errors.Is(err, domain.ErrRateLimited) ||
		errors.Is(err, domain.ErrUnsupportedMedia) ||
		errors.Is(err, domain.ErrAvatarNotReady) ||
		errors.Is(err, domain.ErrPermanent) {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if pgErr.Code == "57014" {
			return false
		}
		if strings.HasPrefix(pgErr.Code, "22") ||
			strings.HasPrefix(pgErr.Code, "23") ||
			strings.HasPrefix(pgErr.Code, "42") {
			return false
		}
	}
	return true
}

func (s *Store) complete(ctx context.Context, permit *resilience.Permit, err error) {
	if permit == nil {
		return
	}
	switch {
	case resilience.IsCanceled(ctx, err):
		permit.Cancel()
	case !isDependencyError(err):
		permit.Success()
	default:
		permit.Failure()
	}
}

func (s *Store) Ping(ctx context.Context) (retErr error) {
	permit, err := s.breaker.Allow()
	if err != nil {
		return err
	}
	defer func() { s.complete(ctx, permit, retErr) }()
	return s.Pool.Ping(ctx)
}

type txRunner interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type breakerRunner struct {
	store *Store
	next  txRunner
}

func (r breakerRunner) Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error) {
	permit, err := r.store.breaker.Allow()
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	tag, err := r.next.Exec(ctx, sql, arguments...)
	r.store.complete(ctx, permit, err)
	return tag, err
}

func (r breakerRunner) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	permit, err := r.store.breaker.Allow()
	if err != nil {
		return nil, err
	}
	rows, err := r.next.Query(ctx, sql, args...)
	if err != nil {
		r.store.complete(ctx, permit, err)
		return nil, err
	}
	return &breakerRows{Rows: rows, store: r.store, ctx: ctx, permit: permit}, nil
}

func (r breakerRunner) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	permit, err := r.store.breaker.Allow()
	if err != nil {
		return failingRow{err: err}
	}
	return breakerRow{
		row:    r.next.QueryRow(ctx, sql, args...),
		store:  r.store,
		ctx:    ctx,
		permit: permit,
	}
}

type breakerRow struct {
	row    pgx.Row
	store  *Store
	ctx    context.Context
	permit *resilience.Permit
}

func (r breakerRow) Scan(dest ...any) error {
	err := r.row.Scan(dest...)
	r.store.complete(r.ctx, r.permit, err)
	return err
}

type failingRow struct{ err error }

func (r failingRow) Scan(...any) error { return r.err }

type breakerRows struct {
	pgx.Rows
	store  *Store
	ctx    context.Context
	permit *resilience.Permit
}

func (r *breakerRows) Scan(dest ...any) error {
	err := r.Rows.Scan(dest...)
	if err != nil {
		r.store.complete(r.ctx, r.permit, err)
	}
	return err
}

func (r *breakerRows) Err() error {
	err := r.Rows.Err()
	r.store.complete(r.ctx, r.permit, err)
	return err
}

func (r *breakerRows) Close() {
	r.Rows.Close()
	r.store.complete(r.ctx, r.permit, r.Rows.Err())
}

func (s *Store) runner(ctx context.Context) txRunner {
	if runner, ok := ctx.Value(runnerKey{}).(txRunner); ok {
		return runner
	}
	if tx, ok := ctx.Value(ctxKey{}).(pgx.Tx); ok {
		return tx
	}
	return breakerRunner{store: s, next: s.Pool}
}

func (s *Store) WithinTx(ctx context.Context, fn func(ctx context.Context) error) (retErr error) {
	permit, err := s.breaker.Allow()
	if err != nil {
		return err
	}
	defer func() { s.complete(ctx, permit, retErr) }()
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	txCtx := context.WithValue(ctx, ctxKey{}, tx)
	if err := fn(txCtx); err != nil {
		_ = tx.Rollback(ctx)
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	return nil
}

func (s *Store) CreateUser(ctx context.Context, user domain.User) error {
	_, err := s.runner(ctx).Exec(ctx,
		`INSERT INTO users(id, login, password_hash, created_at) VALUES($1,$2,$3,$4)`,
		user.ID, user.Login, user.PasswordHash, user.CreatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return domain.ErrConflict
		}
		return err
	}
	return nil
}

func (s *Store) GetUserByLogin(ctx context.Context, login string) (domain.User, error) {
	var u domain.User
	err := s.runner(ctx).QueryRow(ctx,
		`SELECT id, login, password_hash, created_at FROM users WHERE login=$1`, login).
		Scan(&u.ID, &u.Login, &u.PasswordHash, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, domain.ErrNotFound
	}
	return u, err
}

func (s *Store) GetUserByID(ctx context.Context, id string) (domain.User, error) {
	var u domain.User
	err := s.runner(ctx).QueryRow(ctx,
		`SELECT id, login, password_hash, created_at FROM users WHERE id=$1`, id).
		Scan(&u.ID, &u.Login, &u.PasswordHash, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.User{}, domain.ErrNotFound
	}
	return u, err
}

func (s *Store) CreateAvatar(ctx context.Context, a domain.Avatar) error {
	_, err := s.runner(ctx).Exec(ctx,
		`INSERT INTO avatars(id,user_id,status,original_name,content_type,size_bytes,original_key,processed_key,error,created_at,updated_at)
		 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		a.ID, a.UserID, a.Status, a.OriginalName, a.ContentType, a.Size, a.OriginalKey, a.ProcessedKey, a.Error, a.CreatedAt, a.UpdatedAt)
	return err
}

func (s *Store) GetAvatarByID(ctx context.Context, id string) (domain.Avatar, error) {
	var a domain.Avatar
	err := s.runner(ctx).QueryRow(ctx,
		`SELECT id,user_id,status,original_name,content_type,size_bytes,original_key,processed_key,error,created_at,updated_at
		 FROM avatars WHERE id=$1`, id).
		Scan(&a.ID, &a.UserID, &a.Status, &a.OriginalName, &a.ContentType, &a.Size, &a.OriginalKey, &a.ProcessedKey, &a.Error, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Avatar{}, domain.ErrNotFound
	}
	return a, err
}

func (s *Store) ListAvatarsByUser(ctx context.Context, userID string) ([]domain.Avatar, error) {
	rows, err := s.runner(ctx).Query(ctx,
		`SELECT id,user_id,status,original_name,content_type,size_bytes,original_key,processed_key,error,created_at,updated_at
		 FROM avatars WHERE user_id=$1 ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Avatar
	for rows.Next() {
		var a domain.Avatar
		if err := rows.Scan(&a.ID, &a.UserID, &a.Status, &a.OriginalName, &a.ContentType, &a.Size, &a.OriginalKey, &a.ProcessedKey, &a.Error, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) UpdateAvatarStatus(ctx context.Context, id string, status domain.AvatarStatus, processedKey string, errMsg string) error {
	tag, err := s.runner(ctx).Exec(ctx,
		`UPDATE avatars SET status=$2, processed_key=$3, error=$4, updated_at=now() WHERE id=$1`,
		id, status, processedKey, errMsg)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) DeleteAvatar(ctx context.Context, id string, userID string) error {
	tag, err := s.runner(ctx).Exec(ctx, `DELETE FROM avatars WHERE id=$1 AND user_id=$2`, id, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var owner string
		err := s.runner(ctx).QueryRow(ctx, `SELECT user_id FROM avatars WHERE id=$1`, id).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrNotFound
		}
		if err != nil {
			return err
		}
		return domain.ErrForbidden
	}
	return nil
}

func (s *Store) EnsureAvatarShareToken(ctx context.Context, id, userID, newToken string) (string, error) {
	var token string
	err := s.runner(ctx).QueryRow(ctx,
		`UPDATE avatars
		 SET share_token = CASE WHEN share_token = '' THEN $3 ELSE share_token END,
		     updated_at = CASE WHEN share_token = '' THEN now() ELSE updated_at END
		 WHERE id = $1 AND user_id = $2
		 RETURNING share_token`,
		id, userID, newToken).
		Scan(&token)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", domain.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return token, nil
}

func (s *Store) RevokeAvatarShareToken(ctx context.Context, id, userID string) error {
	tag, err := s.runner(ctx).Exec(ctx,
		`UPDATE avatars
		 SET share_token = '',
		     updated_at = CASE WHEN share_token <> '' THEN now() ELSE updated_at END
		 WHERE id = $1 AND user_id = $2`,
		id, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (s *Store) GetAvatarByShareToken(ctx context.Context, token string) (domain.Avatar, error) {
	var a domain.Avatar
	err := s.runner(ctx).QueryRow(ctx,
		`SELECT id,user_id,status,original_name,content_type,size_bytes,original_key,processed_key,error,created_at,updated_at
		 FROM avatars WHERE share_token = $1 AND share_token <> ''`, token).
		Scan(&a.ID, &a.UserID, &a.Status, &a.OriginalName, &a.ContentType, &a.Size, &a.OriginalKey, &a.ProcessedKey, &a.Error, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Avatar{}, domain.ErrNotFound
	}
	return a, err
}

func (s *Store) CreateOutboxEvent(ctx context.Context, e domain.OutboxEvent) error {
	_, err := s.runner(ctx).Exec(ctx,
		`INSERT INTO outbox_events(id,event_id,aggregate_id,event_type,payload,traceparent,status,attempts,available_at,created_at)
		 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		e.ID, e.EventID, e.AggregateID, e.EventType, e.Payload, e.TraceParent, e.Status, e.Attempts, e.AvailableAt, e.CreatedAt)
	return err
}

func (s *Store) ClaimOutboxPending(ctx context.Context, limit int) ([]domain.OutboxEvent, error) {
	rows, err := s.runner(ctx).Query(ctx, `
		UPDATE outbox_events
		SET status='processing', attempts=attempts+1
		WHERE id IN (
			SELECT id FROM outbox_events
			WHERE status='pending' AND available_at <= now()
			ORDER BY created_at
			FOR UPDATE SKIP LOCKED
			LIMIT $1
		)
		RETURNING id,event_id,aggregate_id,event_type,payload,traceparent,status,attempts,available_at,created_at`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.OutboxEvent
	for rows.Next() {
		var e domain.OutboxEvent
		if err := rows.Scan(&e.ID, &e.EventID, &e.AggregateID, &e.EventType, &e.Payload, &e.TraceParent, &e.Status, &e.Attempts, &e.AvailableAt, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) MarkOutboxSent(ctx context.Context, id string) error {
	_, err := s.runner(ctx).Exec(ctx, `UPDATE outbox_events SET status='sent' WHERE id=$1`, id)
	return err
}

func (s *Store) MarkOutboxFailed(ctx context.Context, id string, next time.Time) error {
	_, err := s.runner(ctx).Exec(ctx, `UPDATE outbox_events SET status='pending', available_at=$2 WHERE id=$1`, id, next)
	return err
}

func (s *Store) IsProcessedEvent(ctx context.Context, eventID string) (bool, error) {
	var exists bool
	err := s.runner(ctx).QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM processed_events WHERE event_id=$1)`, eventID).Scan(&exists)
	return exists, err
}

func (s *Store) MarkProcessedEvent(ctx context.Context, eventID string) (bool, error) {
	tag, err := s.runner(ctx).Exec(ctx, `INSERT INTO processed_events(event_id) VALUES($1) ON CONFLICT (event_id) DO NOTHING`, eventID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}
