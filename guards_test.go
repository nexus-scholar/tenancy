package tenancy_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
)

func guardsManager(t *testing.T, registry tenancy.RegistryFunc) (*tenancy.Manager, string) {
	t.Helper()
	dir := t.TempDir()
	m, err := tenancy.New(tenancy.Config{Directory: dir, Registry: registry})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return m, dir
}

func guardsAllow(_ context.Context, _ string) (bool, error) { return true, nil }

func guardsOperations(m *tenancy.Manager) map[string]func(context.Context, string) error {
	return map[string]func(context.Context, string) error{
		"provision": m.Provision,
		"migrate":   func(ctx context.Context, id string) error { _, err := m.Migrate(ctx, id); return err },
		"read": func(ctx context.Context, id string) error {
			return m.Read(ctx, id, func(context.Context) error { return nil })
		},
	}
}

func TestGuardsRejectInvalidAndUnknownTenants(t *testing.T) {
	m, dir := guardsManager(t, func(context.Context, string) (bool, error) { return false, nil })
	for name, op := range guardsOperations(m) {
		t.Run(name, func(t *testing.T) {
			if err := op(context.Background(), ""); !errors.Is(err, tenancy.ErrInvalidID) {
				t.Errorf("empty ID: got %v, want ErrInvalidID", err)
			}
			if err := op(context.Background(), "unknown"); !errors.Is(err, tenancy.ErrUnknownTenant) {
				t.Errorf("unknown tenant: got %v, want ErrUnknownTenant", err)
			}
		})
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("rejected operations created files: %v", entries)
	}
}

func TestGuardsPropagateRegistryErrors(t *testing.T) {
	sentinel := errors.New("registry unavailable")
	m, dir := guardsManager(t, func(context.Context, string) (bool, error) { return false, sentinel })
	for name, op := range guardsOperations(m) {
		t.Run(name, func(t *testing.T) {
			if err := op(context.Background(), "tenant"); !errors.Is(err, sentinel) {
				t.Errorf("got %v, want registry error", err)
			}
		})
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("registry errors created files: %v", entries)
	}
}

func TestGuardsCanceledContext(t *testing.T) {
	m, dir := guardsManager(t, guardsAllow)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, op := range guardsOperations(m) {
		t.Run(name, func(t *testing.T) {
			if err := op(ctx, "tenant"); !errors.Is(err, context.Canceled) {
				t.Errorf("got %v, want context.Canceled", err)
			}
		})
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("canceled operations created files: %v", entries)
	}
}

func TestGuardsConcurrentProvisionOnlyOneSucceeds(t *testing.T) {
	m, _ := guardsManager(t, guardsAllow)
	const workers = 16
	start := make(chan struct{})
	results := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; results <- m.Provision(context.Background(), "tenant") }()
	}
	close(start)
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else if !errors.Is(err, os.ErrExist) {
			t.Errorf("duplicate provisioning: got %v, want os.ErrExist", err)
		}
	}
	if successes != 1 {
		t.Errorf("got %d successful provisions, want 1", successes)
	}
}

func TestGuardsMissingTenantFileIsNotCreated(t *testing.T) {
	m, dir := guardsManager(t, guardsAllow)
	if _, err := m.Migrate(context.Background(), "missing"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Migrate: got %v, want os.ErrNotExist", err)
	}
	called := false
	err := m.Read(context.Background(), "missing", func(context.Context) error { called = true; return nil })
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Read: got %v, want os.ErrNotExist", err)
	}
	if called {
		t.Error("Read invoked callback for missing file")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("missing-file operations created files: %v", entries)
	}
}
