package tenancy_test

import (
	"context"
	"errors"
	"testing"
	"time"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
	"go.laravel.com/db"
)

func TestScopeNestedWritesPreserveTransaction(t *testing.T) {
	ctx := context.Background()
	m := lifecycleManager(t, nil)
	for _, id := range []string{"alpha", "beta"} {
		if err := m.Provision(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := m.Write(ctx, id, func(c context.Context) error { _, err := db.Exec(c, "CREATE TABLE entries (value TEXT)"); return err }); err != nil {
			t.Fatal(err)
		}
	}
	rollback := errors.New("rollback")
	for _, fail := range []bool{true, false} {
		err := m.Transaction(ctx, "alpha", func(c context.Context) error {
			if err := m.Write(c, "alpha", func(nested context.Context) error {
				_, err := db.Exec(nested, "INSERT INTO entries VALUES ('nested')")
				return err
			}); err != nil {
				return err
			}
			if err := m.Read(c, "alpha", func(nested context.Context) error {
				rows, err := db.Select[string](nested, "SELECT value FROM entries")
				if err == nil && len(rows) != 1 {
					t.Errorf("inside transaction rows = %v", rows)
				}
				return err
			}); err != nil {
				return err
			}
			if err := m.Write(c, "beta", func(context.Context) error { t.Error("cross-tenant callback ran"); return nil }); !errors.Is(err, tenancy.ErrScope) {
				t.Errorf("cross-tenant write = %v", err)
			}
			if fail {
				return rollback
			}
			return nil
		})
		if fail && !errors.Is(err, rollback) {
			t.Fatalf("rollback = %v", err)
		}
		if !fail && err != nil {
			t.Fatalf("commit = %v", err)
		}
		if err := m.Read(ctx, "alpha", func(c context.Context) error {
			rows, err := db.Select[string](c, "SELECT value FROM entries")
			want := 0
			if !fail {
				want = 1
			}
			if err == nil && len(rows) != want {
				t.Errorf("after transaction rows = %v, want %d", rows, want)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestScopeReadToWriteExpiryAndPanicRelease(t *testing.T) {
	ctx := context.Background()
	m := lifecycleManager(t, nil)
	if err := m.Provision(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	var expired context.Context
	if err := m.Read(ctx, "alpha", func(c context.Context) error {
		expired = c
		return m.Write(c, "alpha", func(w context.Context) error {
			_, err := db.Exec(w, "CREATE TABLE entries (value TEXT)")
			return err
		})
	}); err != nil {
		t.Fatalf("read to write: %v", err)
	}
	if _, ok := tenancy.Current(expired); ok {
		t.Error("expired scope remains current")
	}
	if err := m.Read(expired, "alpha", func(context.Context) error { t.Error("expired callback ran"); return nil }); !errors.Is(err, tenancy.ErrScope) {
		t.Errorf("expired read = %v", err)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("expected panic")
			}
		}()
		_ = m.Write(ctx, "alpha", func(context.Context) error { panic("test") })
	}()
	bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := m.Write(bounded, "alpha", func(c context.Context) error {
		_, err := db.Exec(c, "INSERT INTO entries VALUES ('after panic')")
		return err
	}); err != nil {
		t.Fatalf("write after panic: %v", err)
	}
}
