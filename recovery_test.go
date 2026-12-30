package tenancy_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"go.laravel.com/db"
)

func TestSnapshotRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	m := lifecycleManager(t, []db.Migration{{Name: "001_recovery", Run: func(ctx context.Context) error {
		_, err := db.Exec(ctx, "CREATE TABLE recovery_test (value TEXT NOT NULL)")
		return err
	}}})
	if err := m.Provision(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Migrate(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	write := func(value string) {
		t.Helper()
		if err := m.Write(ctx, "alpha", func(ctx context.Context) error {
			_, err := db.Exec(ctx, "INSERT INTO recovery_test VALUES (?)", value)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	write("before")
	snapshot := filepath.Join(t.TempDir(), "snapshot # percent %.sqlite")
	if err := m.Snapshot(ctx, "alpha", snapshot); err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if err := m.Snapshot(ctx, "alpha", snapshot); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing destination: %v", err)
	}
	write("after")
	if err := m.Restore(ctx, "alpha", snapshot); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if err := m.Read(ctx, "alpha", func(ctx context.Context) error {
		rows, err := db.Select[string](ctx, "SELECT value FROM recovery_test")
		if err == nil && (len(rows) != 1 || rows[0] != "before") {
			t.Errorf("restored rows: %v", rows)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreRejectsWrongIdentityAndSidecars(t *testing.T) {
	ctx := context.Background()
	m := lifecycleManager(t, nil)
	for _, id := range []string{"alpha", "beta"} {
		if err := m.Provision(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := filepath.Join(t.TempDir(), "beta.sqlite")
	if err := m.Snapshot(ctx, "beta", snapshot); err != nil {
		t.Fatal(err)
	}
	if err := m.Restore(ctx, "alpha", snapshot); err == nil {
		t.Fatal("wrong tenant identity accepted")
	}
	if err := os.WriteFile(snapshot+"-wal", []byte("sidecar"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Restore(ctx, "beta", snapshot); err == nil {
		t.Fatal("source sidecar accepted")
	}
	if err := m.Read(ctx, "alpha", func(context.Context) error { return nil }); err != nil {
		t.Fatalf("original tenant damaged: %v", err)
	}
}

func TestRecoveryCanceledContext(t *testing.T) {
	m := lifecycleManager(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	path := filepath.Join(t.TempDir(), "missing.sqlite")
	if err := m.Snapshot(ctx, "alpha", path); !errors.Is(err, context.Canceled) {
		t.Fatalf("snapshot: %v", err)
	}
	if err := m.Restore(ctx, "alpha", path); !errors.Is(err, context.Canceled) {
		t.Fatalf("restore: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("canceled snapshot created file: %v", err)
	}
}
