package tenancy

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestSQLRegistryLifecycleAndPersistence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "central.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewSQLRegistry(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := r.Exists(ctx, "tenant"); ok || err != nil {
		t.Fatalf("unknown: %v, %v", ok, err)
	}
	if _, err := r.Lookup(ctx, "tenant"); !errors.Is(err, ErrUnknownTenant) {
		t.Fatalf("unknown lookup: %v", err)
	}
	if err := r.Register(ctx, "tenant"); err != nil {
		t.Fatal(err)
	}
	initial, err := r.Lookup(ctx, "tenant")
	if err != nil || initial.ID != "tenant" || initial.Status != StatusActive || initial.CreatedAt.IsZero() || !initial.CreatedAt.Equal(initial.UpdatedAt) {
		t.Fatalf("initial: %+v, %v", initial, err)
	}
	if err := r.Register(ctx, "tenant"); !errors.Is(err, ErrDuplicateTenant) {
		t.Fatalf("duplicate: %v", err)
	}
	if err := r.Suspend(ctx, "tenant"); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.Exists(ctx, "tenant"); ok || !errors.Is(err, ErrInactiveTenant) {
		t.Fatalf("suspended: %v, %v", ok, err)
	}
	suspended, err := r.Lookup(ctx, "tenant")
	if err != nil || suspended.Status != StatusSuspended || !suspended.CreatedAt.Equal(initial.CreatedAt) || suspended.UpdatedAt.Before(initial.UpdatedAt) {
		t.Fatalf("suspended record: %+v, %v", suspended, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r, err = NewSQLRegistry(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.Lookup(ctx, "tenant"); err != nil || got.Status != StatusSuspended || !got.CreatedAt.Equal(initial.CreatedAt) {
		t.Fatalf("persisted: %+v, %v", got, err)
	}
	if err := r.Resume(ctx, "tenant"); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.Exists(ctx, "tenant"); !ok || err != nil {
		t.Fatalf("resumed: %v, %v", ok, err)
	}
	if err := r.Suspend(ctx, "missing"); !errors.Is(err, ErrUnknownTenant) {
		t.Fatalf("unknown suspend: %v", err)
	}
	if err := r.Resume(ctx, "missing"); !errors.Is(err, ErrUnknownTenant) {
		t.Fatalf("unknown resume: %v", err)
	}
}

func TestSQLRegistryValidationAndCancellation(t *testing.T) {
	ctx := context.Background()
	if _, err := NewSQLRegistry(ctx, nil); err == nil {
		t.Fatal("expected nil database error")
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r, err := NewSQLRegistry(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := NewSQLRegistry(cancelled, db); !errors.Is(err, context.Canceled) {
		t.Fatalf("constructor: %v", err)
	}
	tests := []struct {
		name string
		run  func(context.Context, string) error
	}{
		{"register", r.Register}, {"lookup", func(ctx context.Context, id string) error { _, err := r.Lookup(ctx, id); return err }},
		{"suspend", r.Suspend}, {"resume", r.Resume}, {"exists", func(ctx context.Context, id string) error { _, err := r.Exists(ctx, id); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.run(ctx, " \t"); !errors.Is(err, ErrInvalidID) {
				t.Fatalf("invalid: %v", err)
			}
			if err := tt.run(cancelled, "tenant"); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancelled: %v", err)
			}
		})
	}
}

func TestSuspensionBlocksWarmTenantAndRecovery(t *testing.T) {
	ctx := t.Context()
	central, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "registry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer central.Close()
	reg, err := NewSQLRegistry(ctx, central)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if err = reg.Register(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	m, err := New(Config{Directory: t.TempDir(), Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(context.Background())
	if err = m.Provision(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "a.sqlite")
	if err = m.Snapshot(ctx, "a", file); err != nil {
		t.Fatal(err)
	}
	if err = reg.Suspend(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	s, err := reg.Stats(ctx)
	if err != nil || s.Active != 1 || s.Suspended != 1 {
		t.Fatalf("%+v %v", s, err)
	}
	if err = m.Read(ctx, "a", func(context.Context) error { t.Fatal("suspended reader admitted"); return nil }); !errors.Is(err, ErrInactiveTenant) {
		t.Fatal(err)
	}
	if err = m.Restore(ctx, "a", file); !errors.Is(err, ErrInactiveTenant) {
		t.Fatal(err)
	}
	if err = reg.Resume(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Inspect(ctx, "a"); err != nil {
		t.Fatal(err)
	}
}
