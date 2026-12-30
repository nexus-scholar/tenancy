// Package tenancy manages one local SQLite database per registered tenant
// using Laravel Go. Applications authorize callers and supply stable tenant IDs.
package tenancy

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"go.laravel.com/db"
)

var (
	ErrInvalidID         = errors.New("tenancy: blank tenant ID")
	ErrUnknownTenant     = errors.New("tenancy: unregistered tenant")
	ErrIdentity          = errors.New("tenancy: tenant database identity mismatch")
	ErrBusy              = errors.New("tenancy: tenant is busy")
	ErrClosed            = errors.New("tenancy: manager is shutting down")
	ErrScope             = errors.New("tenancy: incompatible or expired tenant scope")
	ErrExternalOperation = errors.New("tenancy: operation unavailable for externally managed workspaces")
)

// Registry checks the application's central registry. It must be safe for
// concurrent calls. Registration alone does not authorize an end user.
type Registry interface {
	Exists(ctx context.Context, id string) (bool, error)
}

// RegistryFunc adapts a lookup function to Registry.
type RegistryFunc func(context.Context, string) (bool, error)

func (f RegistryFunc) Exists(ctx context.Context, id string) (bool, error) {
	if f == nil {
		return false, errors.New("tenancy: nil registry function")
	}
	return f(ctx, id)
}

// Config configures a manager for one application-owned directory.
type Config struct {
	Directory  string
	Registry   Registry
	Migrations []db.Migration
	// MaxTenants limits resident tenant pools. Zero selects 16.
	MaxTenants int
	// ReadConnections limits reader connections per tenant. Zero selects 2.
	ReadConnections int
	Pragmas         Pragmas
	// External enables access to existing application-managed databases.
	External *ExternalConfig
	// OnEvent receives maintenance results synchronously. It must be concurrency-safe.
	OnEvent func(Event)
}

// Manager owns the handles for a single local directory. Share one instance
// across requests and jobs. Do not copy it or share its directory with other owners.
type Manager struct {
	cfg  Config
	pool *pool
}

// New validates configuration and creates the root directory if needed.
func New(cfg Config) (*Manager, error) {
	if strings.TrimSpace(cfg.Directory) == "" || cfg.Registry == nil {
		return nil, errors.New("tenancy: directory and registry are required")
	}
	if v := reflect.ValueOf(cfg.Registry); (v.Kind() == reflect.Pointer || v.Kind() == reflect.Func) && v.IsNil() {
		return nil, errors.New("tenancy: nil registry")
	}
	if err := cfg.Pragmas.validate(); err != nil {
		return nil, err
	}
	if cfg.External != nil {
		if cfg.External.Resolve == nil || cfg.External.Verify == nil {
			return nil, errors.New("tenancy: external resolver and verifier are required")
		}
		if len(cfg.Migrations) != 0 {
			return nil, errors.New("tenancy: external workspaces manage their own migrations")
		}
		external := *cfg.External
		cfg.External = &external
	}
	if cfg.MaxTenants < 0 || cfg.ReadConnections < 0 {
		return nil, errors.New("tenancy: negative capacity")
	}
	if cfg.MaxTenants == 0 {
		cfg.MaxTenants = 16
	}
	if cfg.ReadConnections == 0 {
		cfg.ReadConnections = 2
	}
	seen := make(map[string]bool)
	for _, m := range cfg.Migrations {
		if strings.TrimSpace(m.Name) == "" || seen[m.Name] || m.Run == nil {
			return nil, fmt.Errorf("tenancy: invalid or duplicate migration %q", m.Name)
		}
		seen[m.Name] = true
	}
	cfg.Migrations = slices.Clone(cfg.Migrations)
	root, err := filepath.Abs(cfg.Directory)
	if err != nil {
		return nil, err
	}
	if cfg.External == nil {
		if err = os.MkdirAll(root, 0700); err != nil {
			return nil, err
		}
	}
	cfg.Directory, err = filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	return &Manager{cfg: cfg, pool: newPool(cfg.MaxTenants)}, nil
}

type maintenanceKey struct{}

func (m *Manager) path(ctx context.Context, id string) (string, error) {
	if m.cfg.External != nil {
		return "", ErrExternalOperation
	}
	return m.dataPath(ctx, id)
}

func (m *Manager) dataPath(ctx context.Context, id string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.TrimSpace(id) == "" {
		return "", ErrInvalidID
	}
	if ctx.Value(maintenanceKey{}) != nil || ctx.Value(scopeKey{}) != nil || db.InTransaction(ctx) {
		return "", ErrScope
	}
	ok, err := m.cfg.Registry.Exists(ctx, id)
	if err != nil {
		return "", fmt.Errorf("tenancy: registry lookup: %w", err)
	}
	if !ok {
		return "", ErrUnknownTenant
	}
	if m.cfg.External != nil {
		return m.externalPath(ctx, id)
	}
	return filepath.Join(m.cfg.Directory, fmt.Sprintf("%x.sqlite", sha256.Sum256([]byte(id)))), nil
}

// Close stops new acquisitions and waits for outstanding callbacks.
func (m *Manager) Close(ctx context.Context) error {
	if ctx.Value(maintenanceKey{}) != nil || ctx.Value(scopeKey{}) != nil {
		return ErrScope
	}
	return m.pool.close(ctx)
}

// Event describes a completed maintenance operation.
type Event struct {
	TenantID, Operation string
	Err                 error
}

func (m *Manager) emit(id, op string, err error) {
	if f := m.cfg.OnEvent; f != nil {
		f(Event{TenantID: id, Operation: op, Err: err})
	}
}
