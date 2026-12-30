package tenancy

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestRetentionLifecycle(t *testing.T) {
	ctx := context.Background()
	m, err := New(Config{Directory: t.TempDir(), Registry: RegistryFunc(func(context.Context, string) (bool, error) { return true, nil })})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(ctx)
	id := "tenant"
	if err := m.Provision(ctx, id); err != nil {
		t.Fatal(err)
	}
	path, err := m.path(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if err := m.Archive(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := checkNotArchived(path); !errors.Is(err, ErrArchived) {
		t.Fatalf("archive marker: %v", err)
	}
	if err := m.Purge(ctx, id, id, time.Hour); !errors.Is(err, ErrRetention) {
		t.Fatalf("old live mtime bypassed retention: %v", err)
	}
	if err := m.Purge(ctx, id, "other", time.Nanosecond); err == nil {
		t.Fatal("confirmation mismatch accepted")
	}
	if err := m.Purge(ctx, id, id, 0); err == nil {
		t.Fatal("zero retention accepted")
	}
	if err := m.Reactivate(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := checkNotArchived(path); err != nil {
		t.Fatal(err)
	}
	if err := m.Archive(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path+".archived", old, old); err != nil {
		t.Fatal(err)
	}
	if err := m.Purge(ctx, id, id, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path + ".archived"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("archive remains: %v", err)
	}
}

func TestRetentionGuards(t *testing.T) {
	ctx := context.Background()
	m, err := New(Config{Directory: t.TempDir(), Registry: RegistryFunc(func(context.Context, string) (bool, error) { return true, nil })})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(ctx)
	if err := m.Provision(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	path, _ := m.path(ctx, "a")
	if err := m.Read(ctx, "a", func(context.Context) error {
		if err := m.Archive(ctx, "a"); !errors.Is(err, ErrBusy) {
			t.Fatalf("busy: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+"-journal", []byte("journal"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Archive(ctx, "a"); !errors.Is(err, ErrBusy) {
		t.Fatalf("journal: %v", err)
	}
	if err := os.Remove(path + "-journal"); err != nil {
		t.Fatal(err)
	}
	if err := m.Archive(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("live"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Reactivate(ctx, "a"); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwrite: %v", err)
	}
	if err := m.Purge(ctx, "a", "a", time.Nanosecond); !errors.Is(err, os.ErrExist) {
		t.Fatalf("live purge: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "live" {
		t.Fatalf("live changed: %q %v", data, err)
	}
}

func TestRetentionRejectsWrongIdentity(t *testing.T) {
	ctx := context.Background()
	m, err := New(Config{Directory: t.TempDir(), Registry: RegistryFunc(func(context.Context, string) (bool, error) { return true, nil })})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(ctx)
	if err := m.Provision(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if err := m.Provision(ctx, "b"); err != nil {
		t.Fatal(err)
	}
	a, _ := m.path(ctx, "a")
	b, _ := m.path(ctx, "b")
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(b, a); err != nil {
		t.Fatal(err)
	}
	if err := m.Archive(ctx, "a"); !errors.Is(err, ErrIdentity) {
		t.Fatalf("wrong identity: %v", err)
	}
	if _, err := os.Stat(a); err != nil {
		t.Fatalf("live removed: %v", err)
	}
}
