package tenancy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Status describes whether a tenant may be accessed.
type Status string

const (
	StatusActive    Status = "active"
	StatusSuspended Status = "suspended"
)

var (
	ErrInactiveTenant  = errors.New("tenancy: inactive tenant")
	ErrDuplicateTenant = errors.New("tenancy: tenant already registered")
)

// TenantRecord is the central registry's lifecycle metadata for a tenant.
type TenantRecord struct {
	ID        string
	Status    Status
	CreatedAt time.Time
	UpdatedAt time.Time
}

// SQLRegistry stores tenant metadata in a caller-owned SQLite pool. The caller
// is responsible for closing the pool and configuring its SQLite connections.
type SQLRegistry struct{ db *sql.DB }

// NewSQLRegistry initializes the registry table in db.
func NewSQLRegistry(ctx context.Context, db *sql.DB) (*SQLRegistry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if db == nil {
		return nil, errors.New("tenancy: nil registry database")
	}
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS _tenancy_registry (
  tenant_id TEXT PRIMARY KEY NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('active', 'suspended')),
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
 )`)
	if err != nil {
		return nil, fmt.Errorf("tenancy: initialize registry: %w", err)
	}
	return &SQLRegistry{db: db}, nil
}

func registryValidate(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return ErrInvalidID
	}
	return nil
}

// Register adds a new active tenant. Existing records are never overwritten.
func (r *SQLRegistry) Register(ctx context.Context, id string) error {
	if err := registryValidate(ctx, id); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	result, err := r.db.ExecContext(ctx, `INSERT INTO _tenancy_registry (tenant_id, status, created_at, updated_at) VALUES (?, ?, ?, ?) ON CONFLICT(tenant_id) DO NOTHING`, id, StatusActive, now, now)
	if err != nil {
		return fmt.Errorf("tenancy: register: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("tenancy: register: %w", err)
	}
	if n == 0 {
		return ErrDuplicateTenant
	}
	return nil
}

// Lookup returns the tenant record, including suspended tenants.
func (r *SQLRegistry) Lookup(ctx context.Context, id string) (TenantRecord, error) {
	var record TenantRecord
	if err := registryValidate(ctx, id); err != nil {
		return record, err
	}
	var created, updated string
	err := r.db.QueryRowContext(ctx, `SELECT tenant_id, status, created_at, updated_at FROM _tenancy_registry WHERE tenant_id = ?`, id).Scan(&record.ID, &record.Status, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return TenantRecord{}, ErrUnknownTenant
	}
	if err != nil {
		return TenantRecord{}, fmt.Errorf("tenancy: lookup: %w", err)
	}
	record.CreatedAt, err = time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return TenantRecord{}, fmt.Errorf("tenancy: invalid registry creation time: %w", err)
	}
	record.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated)
	if err != nil {
		return TenantRecord{}, fmt.Errorf("tenancy: invalid registry update time: %w", err)
	}
	return record, nil
}

func (r *SQLRegistry) setStatus(ctx context.Context, id string, status Status) error {
	if err := registryValidate(ctx, id); err != nil {
		return err
	}
	result, err := r.db.ExecContext(ctx, `UPDATE _tenancy_registry SET status = ?, updated_at = ? WHERE tenant_id = ?`, status, time.Now().UTC().Format(time.RFC3339Nano), id)
	if err != nil {
		return fmt.Errorf("tenancy: update tenant status: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("tenancy: update tenant status: %w", err)
	}
	if n == 0 {
		return ErrUnknownTenant
	}
	return nil
}

// Suspend marks a registered tenant inactive. It does not close existing scopes.
func (r *SQLRegistry) Suspend(ctx context.Context, id string) error {
	return r.setStatus(ctx, id, StatusSuspended)
}

// Resume marks a registered tenant active.
func (r *SQLRegistry) Resume(ctx context.Context, id string) error {
	return r.setStatus(ctx, id, StatusActive)
}

// Exists implements Registry. Suspended records return ErrInactiveTenant.
func (r *SQLRegistry) Exists(ctx context.Context, id string) (bool, error) {
	record, err := r.Lookup(ctx, id)
	if errors.Is(err, ErrUnknownTenant) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	switch record.Status {
	case StatusActive:
		return true, nil
	case StatusSuspended:
		return false, ErrInactiveTenant
	default:
		return false, fmt.Errorf("tenancy: invalid tenant status %q", record.Status)
	}
}

// RegistryStats counts persistent records independently of open tenant handles.
type RegistryStats struct {
	Active    int64
	Suspended int64
}

// Stats reads both status counts in one statement.
func (r *SQLRegistry) Stats(ctx context.Context) (RegistryStats, error) {
	var s RegistryStats
	err := r.db.QueryRowContext(ctx, "SELECT count(*) FILTER (WHERE status='active'), count(*) FILTER (WHERE status='suspended') FROM _tenancy_registry").Scan(&s.Active, &s.Suspended)
	return s, err
}
