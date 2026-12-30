package tenancy_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
	"go.laravel.com/db"
)

func TestExistingWorkspaceCatalog(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	open := func(file string) *sql.DB {
		d, e := sql.Open("sqlite", file)
		must(e)
		t.Cleanup(func() { must(d.Close()) })
		return d
	}
	catalog := open(filepath.Join(root, "catalog.sqlite"))
	exec := func(d *sql.DB, q string, args ...any) { t.Helper(); _, e := d.ExecContext(ctx, q, args...); must(e) }
	exec(catalog, "CREATE TABLE workspace_catalog(id TEXT PRIMARY KEY, path TEXT, state TEXT)")
	const a = "WSP-00000000000000000000000000000001"
	const b = "WSP-00000000000000000000000000000002"
	for id, dir := range map[string]string{a: a, b: "restored"} {
		must(os.Mkdir(filepath.Join(root, dir), 0700))
		d := open(filepath.Join(root, dir, "workspace.sqlite"))
		exec(d, "CREATE TABLE workspace_metadata(id TEXT PRIMARY KEY)")
		exec(d, "INSERT INTO workspace_metadata VALUES (?)", id)
		exec(d, "CREATE TABLE records(value TEXT)")
		exec(d, "PRAGMA user_version=37")
		exec(catalog, "INSERT INTO workspace_catalog VALUES (?,NULLIF(?,?),'active')", id, dir, id)
	}
	registry := tenancy.RegistryFunc(func(c context.Context, id string) (bool, error) {
		var active bool
		e := catalog.QueryRowContext(c, "SELECT EXISTS(SELECT 1 FROM workspace_catalog WHERE id=? AND state='active')", id).Scan(&active)
		return active, e
	})
	resolve := func(c context.Context, id string) (string, error) {
		var dir string
		e := catalog.QueryRowContext(c, "SELECT coalesce(nullif(path,''),id) FROM workspace_catalog WHERE id=? AND state='active'", id).Scan(&dir)
		return dir + string(filepath.Separator) + "workspace.sqlite", e
	}
	var failure error
	verify := func(c context.Context, id string, d *sql.DB) error {
		if failure != nil {
			return failure
		}
		var actual string
		if e := d.QueryRowContext(c, "SELECT id FROM workspace_metadata").Scan(&actual); e != nil {
			return e
		}
		if actual != id {
			return tenancy.ErrIdentity
		}
		return nil
	}
	cfg := tenancy.Config{Directory: root, Registry: registry, External: &tenancy.ExternalConfig{Resolve: resolve, Verify: verify}}
	m, e := tenancy.New(cfg)
	must(e)
	defer func() { must(m.Close(context.Background())) }()
	for _, id := range []string{a, b} {
		must(m.Transaction(ctx, id, func(c context.Context) error {
			_, e := db.Exec(c, "INSERT INTO records VALUES (?)", id)
			return e
		}))
	}
	for _, id := range []string{a, b} {
		must(m.Read(ctx, id, func(c context.Context) error {
			rows, e := db.Select[string](c, "SELECT value FROM records")
			if e != nil {
				return e
			}
			if len(rows) != 1 || rows[0] != id {
				t.Fatalf("%s: %v", id, rows)
			}
			return nil
		}))
	}
	reject := func(id string, want error) {
		t.Helper()
		e := m.Write(ctx, id, func(context.Context) error { t.Fatal("unexpected write admission"); return nil })
		if e == nil || want != nil && !errors.Is(e, want) {
			t.Fatalf("expected %v, got %v", want, e)
		}
	}
	reject("missing", tenancy.ErrUnknownTenant)
	// Revocation after a read lease must still prevent a nested write.
	must(m.Read(ctx, a, func(c context.Context) error {
		exec(catalog, "UPDATE workspace_catalog SET state='pending' WHERE id=?", a)
		e := m.Write(c, a, func(context.Context) error { t.Fatal("revoked lease upgraded"); return nil })
		exec(catalog, "UPDATE workspace_catalog SET state='active' WHERE id=?", a)
		if !errors.Is(e, tenancy.ErrUnknownTenant) {
			t.Fatalf("revoked write: %v", e)
		}
		return nil
	}))
	failure = errors.New("receipt unavailable")
	reject(a, failure)
	failure = nil
	exec(catalog, "UPDATE workspace_catalog SET state='pending' WHERE id=?", a)
	reject(a, tenancy.ErrUnknownTenant)
	exec(catalog, "UPDATE workspace_catalog SET state='active' WHERE id=?", a)
	for _, dir := range []string{"restored", "missing", "../escape", "restored/../" + a, filepath.Join(root, a)} {
		exec(catalog, "UPDATE workspace_catalog SET path=? WHERE id=?", dir, a)
		reject(a, nil)
	}
	if _, e = os.Stat(filepath.Join(root, "missing")); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("implicit provisioning", e)
	}
	exec(catalog, "UPDATE workspace_catalog SET path=NULL WHERE id=?", a)
	target := filepath.Join(root, "artifact")
	_, migration := m.Migrate(ctx, a)
	_, inspection := m.Inspect(ctx, a)
	for _, e := range []error{migration, inspection, m.Provision(ctx, a), m.Archive(ctx, a), m.Reactivate(ctx, a), m.Purge(ctx, a, a, time.Hour), m.Checkpoint(ctx, a), m.Snapshot(ctx, a, target), m.Export(ctx, a, target), m.Restore(ctx, a, target), m.RecoverMissing(ctx, a, target), m.Import(ctx, a, target)} {
		if !errors.Is(e, tenancy.ErrExternalOperation) {
			t.Fatalf("operation returned %v", e)
		}
	}
	if _, e = os.Stat(target); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("unexpected artifact", e)
	}
	d := open(filepath.Join(root, a, "workspace.sqlite"))
	var tables, version int
	var journal string
	must(d.QueryRow("SELECT count(*) FROM sqlite_schema WHERE type='table'").Scan(&tables))
	must(d.QueryRow("PRAGMA user_version").Scan(&version))
	must(d.QueryRow("PRAGMA journal_mode").Scan(&journal))
	if tables != 2 || version != 37 || journal != "delete" {
		t.Fatalf("schema changed %d %d %s", tables, version, journal)
	}
	exec(d, "UPDATE workspace_metadata SET id=?", b)
	reject(a, tenancy.ErrIdentity)
}
