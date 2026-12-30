package tenancy_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
	"go.laravel.com/db"
)

func TestConfigValidation(t *testing.T) {
	reg := tenancy.RegistryFunc(guardsAllow)
	for _, cfg := range []tenancy.Config{
		{Registry: reg}, {Directory: t.TempDir()},
		{Directory: t.TempDir(), Registry: reg, MaxTenants: -1},
		{Directory: t.TempDir(), Registry: reg, ReadConnections: -1},
		{Directory: t.TempDir(), Registry: reg, Migrations: []db.Migration{{Name: "invalid"}}},
	} {
		if _, err := tenancy.New(cfg); err == nil {
			t.Fatal("invalid config accepted")
		}
	}
}

func TestOpaqueIDsAndRegistryRevocation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tenant # %20 عربى")
	active := true
	m, err := tenancy.New(tenancy.Config{Directory: dir, Registry: tenancy.RegistryFunc(func(context.Context, string) (bool, error) { return active, nil })})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(context.Background())
	ctx := t.Context()
	id := "../A?mode=rwc"
	if err = m.Provision(ctx, id); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || filepath.Ext(files[0].Name()) != ".sqlite" {
		t.Fatalf("unexpected files %v: %v", files, err)
	}
	read := func() error {
		return m.Read(ctx, id, func(c context.Context) error {
			if got, ok := tenancy.Current(c); !ok || got != id {
				t.Errorf("current ID %q", got)
			}
			return nil
		})
	}
	if err = read(); err != nil {
		t.Fatal(err)
	}
	active = false
	if !errors.Is(read(), tenancy.ErrUnknownTenant) {
		t.Fatal("cached tenant survived revocation")
	}
}

func TestMaintenanceRejectsLiveLease(t *testing.T) {
	m := lifecycleManager(t, nil)
	ctx := t.Context()
	if err := m.Provision(ctx, "A"); err != nil {
		t.Fatal(err)
	}
	if err := m.Read(ctx, "A", func(c context.Context) error {
		if _, err := m.Migrate(ctx, "A"); !errors.Is(err, tenancy.ErrBusy) {
			t.Fatalf("got %v", err)
		}
		if err := m.Close(c); !errors.Is(err, tenancy.ErrScope) {
			t.Fatalf("got %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
