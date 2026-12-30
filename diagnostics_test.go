package tenancy_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
	"go.laravel.com/db"
)

func TestInspectLifecycle(t *testing.T) {
	ctx := context.Background()
	m := lifecycleManager(t, []db.Migration{{Name: "001_items", Run: func(c context.Context) error { _, err := db.Exec(c, "CREATE TABLE items (name TEXT)"); return err }}})
	if _, err := m.Inspect(ctx, "a"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
	if err := m.Provision(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	before, err := m.Inspect(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if before.SizeBytes <= 0 || !slices.Equal(before.QuickCheck, []string{"ok"}) || !slices.Equal(before.PendingMigrations, []string{"001_items"}) || len(before.Tables) != 0 {
		t.Fatalf("before: %+v", before)
	}
	again, err := m.Inspect(ctx, "a")
	if err != nil || again.SizeBytes != before.SizeBytes || !slices.Equal(again.PendingMigrations, before.PendingMigrations) {
		t.Fatalf("repeat: %+v %v", again, err)
	}
	if _, err := m.Migrate(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	after, err := m.Inspect(ctx, "a")
	if err != nil || !slices.Equal(after.Tables, []string{"items"}) || !slices.Equal(after.AppliedMigrations, []string{"001_items"}) || len(after.PendingMigrations) != 0 {
		t.Fatalf("after: %+v %v", after, err)
	}
	if err := m.Read(ctx, "a", func(context.Context) error {
		s := m.Stats()
		if s.Active != 1 || s.Leases != 1 || s.Idle != 0 {
			t.Errorf("active stats: %+v", s)
		}
		if _, err := m.Inspect(ctx, "a"); !errors.Is(err, tenancy.ErrBusy) {
			t.Errorf("busy inspection: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if s := m.Stats(); s.Idle != 1 || s.Active != 0 || s.Reserved != 0 {
		t.Fatalf("idle stats: %+v", s)
	}
}
