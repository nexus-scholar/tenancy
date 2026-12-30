package tenancy_test

import (
	"context"
	"errors"
	"os"
	"testing"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
	"go.laravel.com/db"
)

func lifecycleManager(t *testing.T, migrations []db.Migration) *tenancy.Manager {
	t.Helper()
	m, err := tenancy.New(tenancy.Config{
		Directory:  t.TempDir(),
		Registry:   tenancy.RegistryFunc(func(context.Context, string) (bool, error) { return true, nil }),
		Migrations: migrations,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		if err := m.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return m
}

func TestLifecycleMigrationsAndIsolation(t *testing.T) {
	ctx := context.Background()
	migrations := []db.Migration{{Name: "001_create_items", Run: func(ctx context.Context) error {
		_, err := db.Exec(ctx, "CREATE TABLE items (name TEXT NOT NULL)")
		if err != nil {
			return err
		}
		_, err = db.Exec(ctx, "INSERT INTO items (name) VALUES (?)", "seed")
		return err
	}}}
	m := lifecycleManager(t, migrations)
	if err := m.Provision(ctx, "alpha"); err != nil {
		t.Fatalf("Provision alpha: %v", err)
	}
	if err := m.Provision(ctx, "alpha"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("duplicate Provision = %v, want ErrExist", err)
	}
	if err := m.Provision(ctx, "beta"); err != nil {
		t.Fatalf("Provision beta: %v", err)
	}
	if _, err := m.Migrate(ctx, "missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Migrate missing = %v, want ErrNotExist", err)
	}
	if err := m.Read(ctx, "missing", func(context.Context) error { t.Error("missing tenant callback ran"); return nil }); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Read missing = %v, want ErrNotExist", err)
	}
	for _, id := range []string{"alpha", "beta"} {
		n, err := m.Migrate(ctx, id)
		if err != nil || n != 1 {
			t.Fatalf("Migrate %s = %d, %v; want 1, nil", id, n, err)
		}
		n, err = m.Migrate(ctx, id)
		if err != nil || n != 0 {
			t.Fatalf("repeat Migrate %s = %d, %v; want 0, nil", id, n, err)
		}
	}
	for _, id := range []string{"alpha", "beta"} {
		err := m.Read(ctx, id, func(ctx context.Context) error {
			rows, err := db.Select[string](ctx, "SELECT name FROM items")
			if err != nil {
				return err
			}
			if len(rows) != 1 || rows[0] != "seed" {
				t.Errorf("%s rows = %v, want [seed]", id, rows)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("Read %s: %v", id, err)
		}
	}
	err := m.Read(ctx, "alpha", func(ctx context.Context) error {
		_, err := db.Exec(ctx, "INSERT INTO items (name) VALUES (?)", "forbidden")
		return err
	})
	if err == nil {
		t.Fatal("write in Read succeeded")
	}
	if err := m.Read(ctx, "beta", func(ctx context.Context) error {
		rows, err := db.Select[string](ctx, "SELECT name FROM items")
		if err == nil && (len(rows) != 1 || rows[0] != "seed") {
			t.Errorf("beta changed: %v", rows)
		}
		return err
	}); err != nil {
		t.Fatalf("Read beta: %v", err)
	}
}

func TestLifecycleFailedMigrationRollsBackAndRetries(t *testing.T) {
	ctx := context.Background()
	fail := true
	sentinel := errors.New("migration failure")
	m := lifecycleManager(t, []db.Migration{{Name: "001_retry", Run: func(ctx context.Context) error {
		if _, err := db.Exec(ctx, "CREATE TABLE retry_items (value TEXT)"); err != nil {
			return err
		}
		if _, err := db.Exec(ctx, "INSERT INTO retry_items VALUES ('ok')"); err != nil {
			return err
		}
		if fail {
			return sentinel
		}
		return nil
	}}})
	if err := m.Provision(ctx, "alpha"); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if _, err := m.Migrate(ctx, "alpha"); !errors.Is(err, sentinel) {
		t.Fatalf("failed Migrate = %v, want sentinel", err)
	}
	if err := m.Read(ctx, "alpha", func(ctx context.Context) error {
		rows, err := db.Select[string](ctx, "SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'retry_items'")
		if err == nil && len(rows) != 0 {
			t.Errorf("failed migration left table: %v", rows)
		}
		return err
	}); err != nil {
		t.Fatalf("Read after failed migration: %v", err)
	}
	fail = false
	if n, err := m.Migrate(ctx, "alpha"); err != nil || n != 1 {
		t.Fatalf("retry Migrate = %d, %v; want 1, nil", n, err)
	}
	if n, err := m.Migrate(ctx, "alpha"); err != nil || n != 0 {
		t.Fatalf("repeat Migrate = %d, %v; want 0, nil", n, err)
	}
}
