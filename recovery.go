package tenancy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Snapshot writes a consistent standalone SQLite backup without replacing destination.
func (m *Manager) Snapshot(ctx context.Context, id, destination string) error {
	err := m.snapshot(ctx, id, destination)
	m.emit(id, "snapshot", err)
	return err
}

func (m *Manager) snapshot(ctx context.Context, id, destination string) error {
	if m.cfg.External != nil {
		return ErrExternalOperation
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return m.withHandles(ctx, id, func(h *handles) error {
		if _, err := os.Lstat(destination); err == nil {
			return os.ErrExist
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		stage, err := os.CreateTemp(filepath.Dir(destination), ".snapshot-*.sqlite")
		if err != nil {
			return err
		}
		tmp := stage.Name()
		defer os.Remove(tmp)
		if err = stage.Close(); err != nil {
			return err
		}
		if err = rejectRecoverySidecars(destination); err != nil {
			return err
		}
		if _, err = h.writer.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
			return fmt.Errorf("snapshot: %w", err)
		}
		if err = inspectRecoveryFile(ctx, tmp, id); err != nil {
			return fmt.Errorf("snapshot verification: %w", err)
		}
		if err = rejectRecoverySidecars(tmp); err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = os.Link(tmp, destination); err != nil {
			return fmt.Errorf("publish snapshot: %w", err)
		}
		return nil
	})
}

// Restore replaces an existing, idle tenant database with a verified snapshot.
// The prior database is retained under a unique .rollback-*.sqlite filename.
func (m *Manager) Restore(ctx context.Context, id, source string) error {
	err := m.restore(ctx, id, source)
	m.emit(id, "restore", err)
	return err
}

func (m *Manager) restore(ctx context.Context, id, source string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := m.path(ctx, id)
	if err != nil {
		return err
	}
	return m.pool.exclusive(ctx, id, func() error {
		if err := checkNotArchived(target); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := regularRecoveryFile(target); err != nil {
			return err
		}
		if err := regularRecoveryFile(source); err != nil {
			return err
		}
		targetInfo, err := os.Lstat(target)
		if err != nil {
			return err
		}
		sourceInfo, err := os.Lstat(source)
		if err != nil {
			return err
		}
		if os.SameFile(targetInfo, sourceInfo) {
			return errors.New("restore source must be separate from the tenant database")
		}
		if err := rejectRecoverySidecars(target); err != nil {
			return err
		}
		return withVerifiedCopy(ctx, id, source, filepath.Dir(target), func(stagePath string) error {
			if err := rejectRecoverySidecars(target); err != nil {
				return err
			}
			rollback, err := unusedRecoveryPath(filepath.Dir(target), ".rollback-*.sqlite")
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := os.Link(target, rollback); err != nil {
				return fmt.Errorf("retain original: %w", err)
			}
			if err := os.Rename(stagePath, target); err != nil {
				restoreErr := os.Remove(rollback)
				return errors.Join(fmt.Errorf("install restore: %w", err), restoreErr)
			}
			return nil
		})
	})
}

// VerifySnapshot checks the integrity and tenant identity of a standalone
// snapshot on a temporary copy. It needs no manager or live tenant database.
// Only verify trusted offline files. This is not an authenticity check.
func VerifySnapshot(ctx context.Context, id, source string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return ErrInvalidID
	}
	if err := regularRecoveryFile(source); err != nil {
		return err
	}
	return withVerifiedCopy(ctx, id, source, os.TempDir(), func(string) error { return ctx.Err() })
}

func withVerifiedCopy(ctx context.Context, id, source, dir string, fn func(string) error) error {
	return withStagedCopy(ctx, source, dir, func(stagePath string) error {
		if err := inspectRecoveryFile(ctx, stagePath, id); err != nil {
			return fmt.Errorf("snapshot verification: %w", err)
		}
		if err := rejectRecoverySidecars(stagePath); err != nil {
			return err
		}
		return fn(stagePath)
	})
}

func withStagedCopy(ctx context.Context, source, dir string, fn func(string) error) error {
	if err := rejectRecoverySidecars(source); err != nil {
		return err
	}
	src, err := os.Open(source)
	if err != nil {
		return err
	}
	stage, err := os.CreateTemp(dir, ".verify-*.sqlite")
	if err != nil {
		_ = src.Close()
		return err
	}
	stagePath := stage.Name()
	defer os.Remove(stagePath)
	_, copyErr := io.Copy(stage, &recoveryContextReader{ctx: ctx, r: src})
	syncErr := stage.Sync()
	closeErr := errors.Join(stage.Close(), src.Close())
	if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
		return fmt.Errorf("stage snapshot: %w", err)
	}
	if err := rejectRecoverySidecars(source); err != nil {
		return err
	}
	return fn(stagePath)
}

type recoveryContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *recoveryContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func unusedRecoveryPath(dir, pattern string) (string, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	name := f.Name()
	if err = f.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	if err = os.Remove(name); err != nil {
		return "", err
	}
	return name, nil
}

func regularRecoveryFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("recovery file %q is not regular", path)
	}
	return nil
}

func rejectRecoverySidecars(path string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		_, err := os.Lstat(path + suffix)
		if err == nil {
			return fmt.Errorf("%w: SQLite sidecar exists for %q", ErrBusy, path)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func inspectRecoveryFile(ctx context.Context, path, id string) (err error) {
	d, err := openDB(ctx, path, false)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	var checks []string
	if err = d.SelectInto(ctx, &checks, "PRAGMA integrity_check"); err != nil {
		return err
	}
	if len(checks) != 1 || checks[0] != "ok" {
		return fmt.Errorf("SQLite integrity check failed: %v", checks)
	}
	return verifyIdentity(ctx, d, id)
}
