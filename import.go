package tenancy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// RecoverMissing installs a verified raw snapshot only when the registered
// tenant has no database. Restore is the separate, replacing operation.
func (m *Manager) RecoverMissing(ctx context.Context, id, source string) error {
	err := m.recoverMissing(ctx, id, source)
	m.emit(id, "recover_missing", err)
	return err
}

func (m *Manager) recoverMissing(ctx context.Context, id, source string) error {
	return m.installMissing(ctx, id, func(dir string, publish func(string) error) error {
		if err := regularRecoveryFile(source); err != nil {
			return err
		}
		return withVerifiedCopy(ctx, id, source, dir, publish)
	})
}

// Import installs a verified export under its original registered ID.
// It never replaces a live workspace or runs application migrations.
func (m *Manager) Import(ctx context.Context, id, source string) error {
	return m.ImportAs(ctx, id, id, source)
}

// ImportAs imports an export from expectedID into a new registered targetID.
// The caller must authorize both sides. Only the internal identity changes,
// never application rows, external references or migration histories.
func (m *Manager) ImportAs(ctx context.Context, expectedID, targetID, source string) error {
	err := m.importAs(ctx, expectedID, targetID, source)
	m.emit(targetID, "import", err)
	return err
}

func (m *Manager) importAs(ctx context.Context, expectedID, targetID, source string) error {
	if strings.TrimSpace(expectedID) == "" {
		return ErrInvalidID
	}
	return m.installMissing(ctx, targetID, func(dir string, publish func(string) error) error {
		return withExport(ctx, source, func(manifest ExportManifest, payload string) error {
			if manifest.TenantKey != expectedID {
				return ErrIdentity
			}
			return withStagedCopy(ctx, payload, dir, func(stage string) error {
				if err := bindImportedIdentity(ctx, stage, expectedID, targetID); err != nil {
					return err
				}
				if err := inspectRecoveryFile(ctx, stage, targetID); err != nil {
					return err
				}
				return publish(stage)
			})
		})
	})
}

func bindImportedIdentity(ctx context.Context, path, from, to string) (err error) {
	d, err := openDB(ctx, path, false)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	var count int
	if err = d.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE lower(name)='_tenancy_identity'").Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		return initializeIdentity(ctx, d, to)
	}
	if err = verifyIdentity(ctx, d, from); err != nil {
		return err
	}
	if from == to {
		return nil
	}
	_, err = d.ExecContext(ctx, "UPDATE _tenancy_identity SET tenant_id=? WHERE singleton=1", to)
	return err
}

// Staging beside the target allows atomic, no-overwrite publication via Link.
func (m *Manager) installMissing(ctx context.Context, id string, prepare func(string, func(string) error) error) error {
	target, err := m.path(ctx, id)
	if err != nil {
		return err
	}
	return m.pool.exclusive(ctx, id, func() error {
		if err := checkNotArchived(target); err != nil {
			return err
		}
		if _, err := os.Lstat(target); err == nil {
			return os.ErrExist
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := rejectRecoverySidecars(target); err != nil {
			return err
		}
		return prepare(filepath.Dir(target), func(stage string) error {
			if err := rejectRecoverySidecars(stage); err != nil {
				return err
			}
			if err := rejectRecoverySidecars(target); err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			return os.Link(stage, target)
		})
	})
}
