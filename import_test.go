package tenancy_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
	"go.laravel.com/db"
)

func TestPHPWorkspaceRoundTrip(t *testing.T) {
	checkout := os.Getenv("TENANCY_PHP_CHECKOUT")
	if checkout == "" {
		t.Skip("set TENANCY_PHP_CHECKOUT to the installed PHP checkout")
	}
	dir := t.TempDir()
	php := func(action string) {
		cmd := exec.CommandContext(t.Context(), "php", "testdata/interop.php", checkout, dir, action)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("PHP %s: %v %s", action, err, out)
		}
	}
	php("export")
	m := lifecycleManager(t, nil)
	if err := m.Import(t.Context(), "alpha", filepath.Join(dir, "php.zip")); err != nil {
		t.Fatal(err)
	}
	if err := m.Write(t.Context(), "alpha", func(c context.Context) error {
		_, err := db.Exec(c, "INSERT INTO notes VALUES(2,'Go')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.Export(t.Context(), "alpha", filepath.Join(dir, "go.zip")); err != nil {
		t.Fatal(err)
	}
	php("verify")
}

func TestImportIndependentWorkspace(t *testing.T) {
	ctx := t.Context()
	m := lifecycleManager(t, nil)
	if err := m.Provision(ctx, "A"); err != nil {
		t.Fatal(err)
	}
	if err := m.Write(ctx, "A", func(c context.Context) error {
		_, err := db.Exec(c, "CREATE TABLE notes AS SELECT 'original' AS title")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "archive.zip")
	if err := m.Export(ctx, "A", file); err != nil {
		t.Fatal(err)
	}
	if err := m.Import(ctx, "B", file); !errors.Is(err, tenancy.ErrIdentity) {
		t.Fatalf("wrong source: %v", err)
	}
	if err := m.ImportAs(ctx, "A", "B", file); err != nil {
		t.Fatal(err)
	}
	if err := m.ImportAs(ctx, "A", "B", file); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwrite: %v", err)
	}
	if err := m.Write(ctx, "B", func(c context.Context) error {
		_, err := db.Exec(c, "UPDATE notes SET title='copy'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"A": "original", "B": "copy"} {
		if err := m.Read(ctx, id, func(c context.Context) error {
			rows, err := db.Select[string](c, "SELECT title FROM notes")
			if err == nil && (len(rows) != 1 || rows[0] != want) {
				t.Errorf("%s rows=%v", id, rows)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRecoverMissing(t *testing.T) {
	m := lifecycleManager(t, nil)
	ctx := t.Context()
	if err := m.Provision(ctx, "A"); err != nil {
		t.Fatal(err)
	}
	if err := m.Write(ctx, "A", func(c context.Context) error {
		_, err := db.Exec(c, "CREATE TABLE lost AS SELECT 42 AS answer")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "saved.sqlite")
	if err := m.Snapshot(ctx, "A", file); err != nil {
		t.Fatal(err)
	}
	if err := m.RecoverMissing(ctx, "A", file); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing: %v", err)
	}
	dest := lifecycleManager(t, nil)
	if err := dest.RecoverMissing(ctx, "B", file); !errors.Is(err, tenancy.ErrIdentity) {
		t.Fatalf("wrong ID: %v", err)
	}
	if err := dest.RecoverMissing(ctx, "A", file); err != nil {
		t.Fatal(err)
	}
	if err := dest.Read(ctx, "A", func(c context.Context) error {
		values, err := db.Select[int](c, "SELECT answer FROM lost")
		if err == nil && (len(values) != 1 || values[0] != 42) {
			t.Errorf("restored values %v", values)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := dest.Inspect(ctx, "A"); err != nil {
		t.Fatal(err)
	}
	if _, err := dest.Inspect(ctx, "B"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected B: %v", err)
	}
}
