package tenancy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"

	_ "modernc.org/sqlite"
)

// Inspection describes an existing tenant database at the time of inspection.
// Migration names recorded in the database but absent from configuration are
// included in UnknownMigrations. Table names exclude SQLite and tenancy metadata.
type Inspection struct {
	SizeBytes         int64
	QuickCheck        []string
	Tables            []string
	AppliedMigrations []string
	PendingMigrations []string
	UnknownMigrations []string
}

// Inspect checks an existing registered tenant without applying migrations or
// creating a missing database. It requires the tenant to be idle. An identity
// mismatch returns ErrIdentity; a failed SQLite quick check returns an error.
func (m *Manager) Inspect(ctx context.Context, id string) (out Inspection, err error) {
	path, err := m.path(ctx, id)
	if err != nil {
		return out, err
	}
	return m.inspect(ctx, id, path)
}

func (m *Manager) inspect(ctx context.Context, id, path string) (out Inspection, err error) {
	err = m.pool.exclusive(ctx, id, func() (err error) {
		if err := checkNotArchived(path); err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("tenancy: expected regular file: %s", path)
		}
		out.SizeBytes = info.Size()
		d, err := openInspectionDB(path, false)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, d.Close()) }()
		var stored string
		if err = d.QueryRowContext(ctx, "SELECT tenant_id FROM _tenancy_identity WHERE singleton = 1").Scan(&stored); err != nil {
			return fmt.Errorf("tenancy: read identity: %w", err)
		}
		if stored != id {
			return ErrIdentity
		}
		out.QuickCheck, err = diagnosticStrings(ctx, d, "PRAGMA quick_check")
		if err != nil {
			return err
		}
		if len(out.QuickCheck) != 1 || out.QuickCheck[0] != "ok" {
			return fmt.Errorf("tenancy: SQLite quick check failed: %v", out.QuickCheck)
		}
		tables, err := diagnosticStrings(ctx, d, "SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT GLOB 'sqlite_*' ORDER BY name")
		if err != nil {
			return err
		}
		hasMigrations := false
		for _, name := range tables {
			switch name {
			case "_tenancy_identity":
			case "migrations":
				hasMigrations = true
			default:
				out.Tables = append(out.Tables, name)
			}
		}
		var applied []string
		if hasMigrations {
			applied, err = diagnosticStrings(ctx, d, "SELECT migration FROM migrations ORDER BY migration")
			if err != nil {
				return err
			}
		}
		configured := make(map[string]bool, len(m.cfg.Migrations))
		for _, migration := range m.cfg.Migrations {
			configured[migration.Name] = true
		}
		seen := make(map[string]bool, len(applied))
		for _, name := range applied {
			seen[name] = true
			if configured[name] {
				out.AppliedMigrations = append(out.AppliedMigrations, name)
			} else {
				out.UnknownMigrations = append(out.UnknownMigrations, name)
			}
		}
		for _, migration := range m.cfg.Migrations {
			if !seen[migration.Name] {
				out.PendingMigrations = append(out.PendingMigrations, migration.Name)
			}
		}
		slices.Sort(out.PendingMigrations)
		return nil
	})
	return out, err
}

func openInspectionDB(path string, immutable bool) (*sql.DB, error) {
	u := url.URL{Path: filepath.ToSlash(path)}
	dsn := "file:" + u.EscapedPath() + "?mode=ro"
	// Only a private, standalone export can safely ignore journals and locks.
	if immutable {
		dsn += "&immutable=1"
	}
	return sql.Open("sqlite", dsn)
}

func diagnosticStrings(ctx context.Context, d *sql.DB, query string) (values []string, err error) {
	rows, err := d.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var value string
		if err = rows.Scan(&value); err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

// PoolStats is a point-in-time snapshot of resident tenant slots. Active and
// Idle count tenant slots, while Leases counts concurrent callbacks.
type PoolStats struct {
	Limit    int
	Active   int
	Idle     int
	Reserved int
	Leases   int
	Closed   bool
}

// Stats returns a concurrency-safe snapshot of the manager's pool.
func (m *Manager) Stats() PoolStats {
	p := m.pool
	p.mu.Lock()
	defer p.mu.Unlock()
	s := PoolStats{Limit: p.limit, Closed: p.closed}
	for _, e := range p.entries {
		switch {
		case e.h == nil:
			s.Reserved++
		case e.leases > 0:
			s.Active++
			s.Leases += e.leases
		default:
			s.Idle++
		}
	}
	return s
}
