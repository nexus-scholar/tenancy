package tenancy_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
	"go.laravel.com/db"
)

type registryPointer struct{}

func (*registryPointer) Exists(context.Context, string) (bool, error) { panic("nil registry reached") }

func TestNilRegistryAndResolver(t *testing.T) {
	var reg *registryPointer
	if _, err := tenancy.New(tenancy.Config{Directory: t.TempDir(), Registry: reg}); err == nil {
		t.Fatal("typed nil registry accepted")
	}
	m := lifecycleManager(t, nil)
	w := httptest.NewRecorder()
	m.Middleware(nil, nil)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("unresolved request dispatched") })).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 500 {
		t.Fatalf("status %d", w.Code)
	}
}

func TestAdaptersRequireFreshScope(t *testing.T) {
	m := lifecycleManager(t, nil)
	if err := m.Provision(t.Context(), "A"); err != nil {
		t.Fatal(err)
	}
	err := m.Write(t.Context(), "A", func(ctx context.Context) error {
		if err := m.RunJob(ctx, "A", func(context.Context) error { t.Fatal("job inherited writer"); return nil }); !errors.Is(err, tenancy.ErrScope) {
			t.Fatalf("job: %v", err)
		}
		w := httptest.NewRecorder()
		m.Middleware(func(*http.Request) (string, error) { return "A", nil }, nil)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("handler inherited writer") })).ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/", nil))
		if w.Code != 500 {
			t.Fatalf("status %d", w.Code)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMigrationCannotWaitForOwnLease(t *testing.T) {
	var m *tenancy.Manager
	m = lifecycleManager(t, []db.Migration{{Name: "001_schema", NoTransaction: true, Run: func(ctx context.Context) error {
		if err := m.Read(ctx, "A", func(context.Context) error { return nil }); !errors.Is(err, tenancy.ErrScope) {
			return fmt.Errorf("reentry: %v", err)
		}
		if err := m.Close(ctx); !errors.Is(err, tenancy.ErrScope) {
			return fmt.Errorf("close: %v", err)
		}
		return nil
	}}})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := m.Provision(ctx, "A"); err != nil {
		t.Fatal(err)
	}
	if n, err := m.Migrate(ctx, "A"); err != nil || n != 1 {
		t.Fatalf("migration %d: %v", n, err)
	}
}

func TestProvisionRefusesOrphanedSidecars(t *testing.T) {
	m, dir := guardsManager(t, guardsAllow)
	defer m.Close(context.Background())
	path := filepath.Join(dir, fmt.Sprintf("%x.sqlite", sha256.Sum256([]byte("A"))))
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := os.WriteFile(path+suffix, []byte("orphan"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := m.Provision(t.Context(), "A"); !errors.Is(err, tenancy.ErrBusy) {
			t.Fatalf("%s: %v", suffix, err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("created database beside orphan")
		}
		if err := os.Remove(path + suffix); err != nil {
			t.Fatal(err)
		}
	}
}

func TestVerifySnapshotOffline(t *testing.T) {
	m := lifecycleManager(t, nil)
	path := filepath.Join(t.TempDir(), "copy.sqlite")
	ctx := t.Context()
	if err := m.Provision(ctx, "A"); err != nil {
		t.Fatal(err)
	}
	if err := m.Snapshot(ctx, "A", path); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := tenancy.VerifySnapshot(ctx, "A", path); err != nil {
		t.Fatal(err)
	}
	if err := tenancy.VerifySnapshot(ctx, "B", path); !errors.Is(err, tenancy.ErrIdentity) {
		t.Fatalf("identity: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("snapshot changed")
	}
	if err := os.WriteFile(path, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := tenancy.VerifySnapshot(ctx, "A", path); err == nil {
		t.Fatal("accepted corrupt database")
	}
}
