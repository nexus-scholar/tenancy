package tenancy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"go.laravel.com/db"
	modernsqlite "modernc.org/sqlite"
)

// ExternalConfig integrates existing application-owned databases. Resolve must
// check the application's current catalog and state for every call and return
// a path relative to Config.Directory. Verify must confirm the target's identity
// and application invariants using only read queries. Both must be safe for
// concurrent calls. Neither callback authorizes a user.
//
// The manager does not provision, migrate, archive, restore or otherwise
// manage the lifecycle of external databases. The application owns its root
// directory and must prevent concurrent path or file replacement.
type ExternalConfig struct {
	Resolve func(context.Context, string) (string, error)
	Verify  func(context.Context, string, *sql.DB) error
}

func (m *Manager) externalPath(ctx context.Context, id string) (string, error) {
	relative, err := m.cfg.External.Resolve(ctx, id)
	if err != nil {
		return "", fmt.Errorf("tenancy: external resolution: %w", err)
	}
	if strings.TrimSpace(relative) == "" || filepath.IsAbs(relative) || filepath.VolumeName(relative) != "" {
		return "", errors.New("tenancy: invalid external path")
	}
	relative = filepath.FromSlash(relative)
	clean := filepath.Clean(relative)
	for _, part := range strings.Split(relative, string(filepath.Separator)) {
		if part == ".." {
			return "", errors.New("tenancy: external path contains traversal")
		}
	}
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("tenancy: external path escapes root")
	}
	target := filepath.Join(m.cfg.Directory, clean)
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	// Reject symlinks even if they happen to point inside the root. This also
	// prevents cached handles following a path that later resolves elsewhere.
	rel, err := filepath.Rel(m.cfg.Directory, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.Clean(rel) != clean {
		return "", errors.New("tenancy: unsafe external path")
	}
	info, err := os.Lstat(target)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return "", ErrIdentity
	}
	return target, nil
}

// verifyExternal is also called after writer admission. Catalog state or the
// file may have changed while the caller waited for another writer.
func (m *Manager) verifyExternal(ctx context.Context, id string, h *handles) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ok, err := m.cfg.Registry.Exists(ctx, id)
	if err != nil {
		return fmt.Errorf("tenancy: registry lookup: %w", err)
	}
	if !ok {
		return ErrUnknownTenant
	}
	path, err := m.externalPath(ctx, id)
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if path != h.path || !os.SameFile(h.file, info) {
		return ErrIdentity
	}
	return m.cfg.External.Verify(ctx, id, h.reader.Pool())
}

// existingSQLiteDriver preserves the application's persistent journal mode.
// It still applies the Laravel connector hooks and classifies SQLite errors.
type existingSQLiteDriver struct{ db.Driver }

func (d existingSQLiteDriver) Open(cfg db.Config) (*sql.DB, db.Dialect, error) {
	rest := strings.TrimPrefix(cfg.URL, "sqlite:")
	path, raw, _ := strings.Cut(rest, "?")
	params, err := url.ParseQuery(raw)
	if err != nil {
		return nil, 0, err
	}
	params.Add("_pragma", "foreign_keys(1)")
	params.Add("_pragma", "busy_timeout(5000)")
	params.Set("_time_format", "sqlite")
	params.Set("_timezone", "UTC")
	params.Set("_txlock", "immediate")
	params.Set("_dqs", "0")
	connector, err := modernsqlite.NewConnector(path + "?" + params.Encode())
	if err != nil {
		return nil, 0, err
	}
	pool := sql.OpenDB(cfg.WrapConnector(connector))
	cfg.Apply(pool)
	return pool, db.SQLite, nil
}
