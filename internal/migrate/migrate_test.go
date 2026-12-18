package migrate

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type fakePool struct {
	execErr error
}

func (f fakePool) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, f.execErr
}

func (f fakePool) QueryRow(context.Context, string, ...any) pgx.Row {
	return nil
}

func (f fakePool) Begin(context.Context) (pgx.Tx, error) {
	return nil, errors.New("unexpected begin")
}

func TestRunReportsCreateTableError(t *testing.T) {
	t.Parallel()
	want := errors.New("exec failed")
	err := Run(context.Background(), fakePool{execErr: want})
	if !errors.Is(err, want) {
		t.Fatalf("err=%v", err)
	}
}

func TestMigrationFileIsEmbedded(t *testing.T) {
	t.Parallel()
	entries, err := fs.ReadDir(migrationsFS, "migrations")
	if err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("no migrations embedded")
	}
	b, err := migrationsFS.ReadFile("migrations/" + entries[0].Name())
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	if !strings.Contains(string(b), "CREATE TABLE") {
		t.Fatalf("unexpected migration: %q", b)
	}
}
