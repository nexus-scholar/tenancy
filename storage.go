package tenancy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
)

func openDB(ctx context.Context, path string, readOnly bool) (*db.DB, error) {
	return openConfigured(ctx, path, readOnly, Pragmas{})
}
func (m *Manager) openDB(ctx context.Context, path string, readOnly bool) (*db.DB, error) {
	driver := sqlite.Driver
	if m.cfg.External != nil {
		driver = existingSQLiteDriver{Driver: sqlite.Driver}
	}
	return openWithDriver(ctx, path, readOnly, m.cfg.Pragmas, driver)
}
func openConfigured(ctx context.Context, path string, readOnly bool, p Pragmas) (*db.DB, error) {
	return openWithDriver(ctx, path, readOnly, p, sqlite.Driver)
}
func openWithDriver(ctx context.Context, path string, readOnly bool, p Pragmas, driver db.Driver) (*db.DB, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("tenancy: expected regular file: %s", path)
	}
	mode := "rw"
	if readOnly {
		mode = "ro"
	}
	u := url.URL{Path: filepath.ToSlash(path)}
	cfg := db.Config{URL: "sqlite:file:" + u.EscapedPath() + "?mode=" + mode, MaxConnections: 2}
	if err := p.apply(&cfg); err != nil {
		return nil, err
	}
	d, err := db.Open(cfg, driver)
	if err != nil {
		return nil, err
	}
	if err = d.Pool().PingContext(ctx); err != nil {
		return nil, errors.Join(err, d.Close())
	}
	return d, nil
}

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func verifyIdentity(ctx context.Context, d rowQuerier, id string) error {
	var stored string
	if err := d.QueryRowContext(ctx, "SELECT tenant_id FROM _tenancy_identity WHERE singleton = 1").Scan(&stored); err != nil {
		return fmt.Errorf("tenancy: read identity: %w", err)
	}
	if stored != id {
		return ErrIdentity
	}
	return nil
}

func initializeIdentity(ctx context.Context, d *db.DB, id string) error {
	_, err := d.ExecContext(ctx, "CREATE TABLE _tenancy_identity (singleton INTEGER PRIMARY KEY CHECK(singleton=1), tenant_id TEXT NOT NULL)")
	if err == nil {
		_, err = d.ExecContext(ctx, "INSERT INTO _tenancy_identity VALUES (1, ?)", id)
	}
	return err
}

// Provision initializes a registered tenant without applying migrations.
// A duplicate never overwrites the existing file and returns an os.ErrExist error.
func (m *Manager) Provision(ctx context.Context, id string) error {
	err := m.provision(ctx, id)
	m.emit(id, "provision", err)
	return err
}

func (m *Manager) provision(ctx context.Context, id string) error {
	path, err := m.path(ctx, id)
	if err != nil {
		return err
	}
	// Publish only after SQLite closes and checkpoints the new file.
	return m.pool.exclusive(ctx, id, func() error {
		if err := checkNotArchived(path); err != nil {
			return err
		}
		if _, err := os.Lstat(path); err == nil {
			return os.ErrExist
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := rejectRecoverySidecars(path); err != nil {
			return err
		}
		dir, err := os.MkdirTemp(m.cfg.Directory, ".provision-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		stage := filepath.Join(dir, "new.sqlite")
		if err = os.WriteFile(stage, nil, 0600); err != nil {
			return err
		}
		d, err := m.openDB(ctx, stage, false)
		if err != nil {
			return err
		}
		err = initializeIdentity(ctx, d, id)
		if err = errors.Join(err, d.Close(), ctx.Err()); err != nil {
			return err
		}
		if err := rejectRecoverySidecars(stage); err != nil {
			return err
		}
		return os.Link(stage, path)
	})
}

// Migrate applies pending Laravel migrations to an existing tenant. Completed
// migrations are retained if a later migration fails.
func (m *Manager) Migrate(ctx context.Context, id string) (int, error) {
	count, err := m.migrate(ctx, id)
	m.emit(id, "migrate", err)
	return count, err
}

func (m *Manager) migrate(ctx context.Context, id string) (count int, err error) {
	path, err := m.path(ctx, id)
	if err != nil {
		return 0, err
	}
	err = m.pool.exclusive(ctx, id, func() (result error) {
		if err := checkNotArchived(path); err != nil {
			return err
		}
		d, e := m.openDB(ctx, path, false)
		if e != nil {
			return e
		}
		defer func() { result = errors.Join(result, d.Close()) }()
		if e = verifyIdentity(ctx, d, id); e != nil {
			return e
		}
		migrator := db.Migrator{DB: d, Migrations: m.cfg.Migrations}
		// A nontransactional migration also owns the exclusive tenant slot.
		ctx = context.WithValue(ctx, maintenanceKey{}, true)
		count, e = migrator.Migrate(d.Context(ctx))
		return e
	})
	return count, err
}
