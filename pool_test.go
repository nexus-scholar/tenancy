package tenancy_test

import (
	"context"
	"errors"
	"testing"
	"time"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
)

func TestPoolWaitCancellationAndShutdown(t *testing.T) {
	m, err := tenancy.New(tenancy.Config{Directory: t.TempDir(), MaxTenants: 1, Registry: tenancy.RegistryFunc(func(context.Context, string) (bool, error) { return true, nil })})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, id := range []string{"alpha", "beta"} {
		if err := m.Provision(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	entered := make(chan struct{})
	unblock := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- m.Read(ctx, "alpha", func(context.Context) error { close(entered); <-unblock; return nil })
	}()
	<-entered
	waitCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if err := m.Read(waitCtx, "beta", func(context.Context) error { return nil }); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiting read = %v", err)
	}
	closeCtx, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	if err := m.Close(closeCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("close with active lease = %v", err)
	}
	close(unblock)
	if err := <-done; err != nil {
		t.Errorf("active read = %v", err)
	}
	if err := m.Close(ctx); err != nil {
		t.Errorf("close after release = %v", err)
	}
	if err := m.Read(ctx, "alpha", func(context.Context) error { return nil }); !errors.Is(err, tenancy.ErrClosed) {
		t.Errorf("read after close = %v", err)
	}
}

func TestPoolEvictsIdleTenant(t *testing.T) {
	m, err := tenancy.New(tenancy.Config{Directory: t.TempDir(), MaxTenants: 1, Registry: tenancy.RegistryFunc(func(context.Context, string) (bool, error) { return true, nil })})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(context.Background())
	for _, id := range []string{"a", "b"} {
		if err := m.Provision(context.Background(), id); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"a", "b", "a"} {
		if err := m.Read(context.Background(), id, func(context.Context) error { return nil }); err != nil {
			t.Fatalf("read %s: %v", id, err)
		}
	}
}
