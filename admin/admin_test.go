package admin

import (
	"bytes"
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
	_ "modernc.org/sqlite"
)

func TestCommandsAndConfirmation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	d, err := sql.Open("sqlite", filepath.Join(dir, "registry.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	r, err := tenancy.NewSQLRegistry(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	m, err := tenancy.New(tenancy.Config{Directory: filepath.Join(dir, "tenants"), Registry: r})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(ctx)
	var out, stderr bytes.Buffer
	run := func(args ...string) error { out.Reset(); stderr.Reset(); return Run(ctx, m, r, args, &out, &stderr) }
	for _, args := range [][]string{{"register", "a"}, {"provision", "a"}, {"status", "a"}, {"stats"}, {"snapshot", "a", filepath.Join(dir, "snap.sqlite")}, {"verify", "a", filepath.Join(dir, "snap.sqlite")}} {
		if err := run(args...); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if err := run("restore", "-confirm", "other", "a", filepath.Join(dir, "snap.sqlite")); err == nil {
		t.Fatal("restore accepted wrong confirmation")
	}
	if err := run("restore", "-confirm", "a", "a", filepath.Join(dir, "snap.sqlite")); err != nil {
		t.Fatal(err)
	}
	if err := run("purge", "-confirm", "a", "-min-age", "0s", "a"); err == nil {
		t.Fatal("purge accepted zero age")
	}
	if err := run("unknown"); err == nil {
		t.Fatal("unknown command accepted")
	}
	if err := run("help"); err != nil || !strings.Contains(out.String(), "restore") {
		t.Fatalf("help: %v %q", err, out.String())
	}
}
