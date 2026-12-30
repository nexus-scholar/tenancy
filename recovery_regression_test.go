package tenancy_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
)

func TestRestoreRejectsTargetAndHardLinkAsSource(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	m, err := tenancy.New(tenancy.Config{Directory: dir, Registry: tenancy.RegistryFunc(func(context.Context, string) (bool, error) { return true, nil })})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	if err := m.Provision(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, fmt.Sprintf("%x.sqlite", sha256.Sum256([]byte("alpha"))))
	link := filepath.Join(dir, "alias.sqlite")
	if err := os.Link(target, link); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{target, link} {
		if err := m.Restore(ctx, "alpha", source); err == nil {
			t.Fatalf("accepted self-source %q", source)
		}
		after, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != string(before) {
			t.Fatal("rejected restore changed target")
		}
	}
	rollbacks, err := filepath.Glob(filepath.Join(dir, ".rollback-*.sqlite"))
	if err != nil || len(rollbacks) != 0 {
		t.Fatalf("unexpected rollback files %v: %v", rollbacks, err)
	}
}
