package tenancy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"
)

var ErrArchived = errors.New("tenancy: tenant is archived")
var ErrRetention = errors.New("tenancy: archive retention period has not elapsed")

// checkNotArchived prevents creation or opening of a tenant with an archive.
func checkNotArchived(path string) error {
	_, err := os.Lstat(path + ".archived")
	if err == nil {
		return ErrArchived
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Archive moves an idle tenant to its retained, inaccessible archive. Registry
// suspension is independent and must be managed by the caller.
func (m *Manager) Archive(ctx context.Context, id string) (err error) {
	defer func() { m.emit(id, "archive", err) }()
	path, err := m.path(ctx, id)
	if err != nil {
		return err
	}
	return m.pool.exclusive(ctx, id, func() error {
		archive := path + ".archived"
		if err := checkNotArchived(path); err != nil {
			return err
		}
		if err := rejectRecoverySidecars(path); err != nil {
			return err
		}
		if err := rejectRecoverySidecars(archive); err != nil {
			return err
		}
		if err := inspectRecoveryFile(ctx, path, id); err != nil {
			return err
		}
		if err := rejectRecoverySidecars(path); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.Link(path, archive); err != nil {
			return err
		}
		now := time.Now()
		if err := os.Chtimes(archive, now, now); err != nil {
			return errors.Join(err, os.Remove(archive))
		}
		if err := ctx.Err(); err != nil {
			return errors.Join(err, os.Remove(archive))
		}
		if err := os.Remove(path); err != nil {
			return errors.Join(err, os.Remove(archive))
		}
		return nil
	})
}

// Reactivate restores an archive without replacing any live database.
func (m *Manager) Reactivate(ctx context.Context, id string) (err error) {
	defer func() { m.emit(id, "reactivate", err) }()
	path, err := m.path(ctx, id)
	if err != nil {
		return err
	}
	return m.pool.exclusive(ctx, id, func() error {
		archive := path + ".archived"
		if err := rejectRecoverySidecars(path); err != nil {
			return err
		}
		if err := rejectRecoverySidecars(archive); err != nil {
			return err
		}
		if err := inspectRecoveryFile(ctx, archive, id); err != nil {
			return err
		}
		if err := rejectRecoverySidecars(archive); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.Link(archive, path); err != nil {
			return err
		}
		if err := os.Remove(archive); err != nil {
			return errors.Join(err, os.Remove(path))
		}
		return nil
	})
}

// Purge permanently removes only an archive that has met its retention period.
// confirmID must exactly match id and minAge must be positive.
func (m *Manager) Purge(ctx context.Context, id, confirmID string, minAge time.Duration) (err error) {
	defer func() { m.emit(id, "purge", err) }()
	path, err := m.path(ctx, id)
	if err != nil {
		return err
	}
	if id != confirmID {
		return errors.New("tenancy: confirmation ID mismatch")
	}
	if minAge <= 0 {
		return errors.New("tenancy: retention period must be positive")
	}
	return m.pool.exclusive(ctx, id, func() error {
		archive := path + ".archived"
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("tenancy: live database exists: %w", os.ErrExist)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := rejectRecoverySidecars(path); err != nil {
			return err
		}
		if err := rejectRecoverySidecars(archive); err != nil {
			return err
		}
		info, err := os.Lstat(archive)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("tenancy: archive is not a regular file")
		}
		if time.Since(info.ModTime()) < minAge {
			return ErrRetention
		}
		if err := inspectRecoveryFile(ctx, archive, id); err != nil {
			return err
		}
		if err := rejectRecoverySidecars(archive); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return os.Remove(archive)
	})
}
