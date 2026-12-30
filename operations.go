package tenancy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"go.laravel.com/db"
)

// Synchronous specifies SQLite's durability setting.
type Synchronous string

const (
	SynchronousNormal Synchronous = "NORMAL"
	SynchronousFull   Synchronous = "FULL"
	SynchronousExtra  Synchronous = "EXTRA"
)

// Pragmas configures connection-local SQLite settings. Zero values retain driver defaults.
// BusyTimeout must be an integral number of milliseconds. WALAutoCheckpoint is
// the number of pages; zero retains SQLite's default.
type Pragmas struct {
	BusyTimeout       time.Duration
	WALAutoCheckpoint int
	Synchronous       Synchronous
}

func (p Pragmas) validate() error {
	if p.BusyTimeout < 0 || p.BusyTimeout%time.Millisecond != 0 || p.BusyTimeout/time.Millisecond > 2147483647 {
		return errors.New("tenancy: invalid busy timeout")
	}
	if p.WALAutoCheckpoint < 0 || int64(p.WALAutoCheckpoint) > 2147483647 {
		return errors.New("tenancy: invalid WAL autocheckpoint")
	}
	switch p.Synchronous {
	case "", SynchronousNormal, SynchronousFull, SynchronousExtra:
	default:
		return errors.New("tenancy: invalid synchronous setting")
	}
	return nil
}

func (p Pragmas) apply(cfg *db.Config) error {
	if err := p.validate(); err != nil {
		return err
	}
	if p.BusyTimeout != 0 {
		cfg.Init = append(cfg.Init, fmt.Sprintf("PRAGMA busy_timeout = %d", p.BusyTimeout/time.Millisecond))
	}
	if p.WALAutoCheckpoint != 0 {
		cfg.Init = append(cfg.Init, fmt.Sprintf("PRAGMA wal_autocheckpoint = %d", p.WALAutoCheckpoint))
	}
	if p.Synchronous != "" {
		cfg.Init = append(cfg.Init, "PRAGMA synchronous = "+string(p.Synchronous))
	}
	return nil
}

// DoctorReport summarizes tenant state and recommended actions.
type DoctorReport struct {
	ID         string
	Exists     bool
	Archived   bool
	Inspection Inspection
	Issues     []string
}

// Doctor inspects a registered tenant and reports actionable maintenance issues.
// A missing or archived database is reported as a state, rather than an error.
func (m *Manager) Doctor(ctx context.Context, id string) (report DoctorReport, err error) {
	report.ID = id
	path, err := m.path(ctx, id)
	if err != nil {
		return report, err
	}
	report.Inspection, err = m.inspect(ctx, id, path)
	switch {
	case errors.Is(err, ErrArchived):
		report.Archived = true
		report.Issues = append(report.Issues, "Reactivate the archived tenant before use.")
		return report, nil
	case errors.Is(err, os.ErrNotExist):
		report.Issues = append(report.Issues, "Recover a missing database or provision a new tenant.")
		return report, nil
	case err != nil && !errors.Is(err, ErrIdentity) && report.Inspection.SizeBytes == 0:
		return report, err
	}
	report.Exists = true
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrBusy) || errors.Is(err, ErrClosed) || errors.Is(err, ErrScope) {
			return report, err
		}
		report.Issues = append(report.Issues, "Inspect the database identity and integrity: "+err.Error())
		return report, nil
	}
	if len(report.Inspection.PendingMigrations) > 0 {
		report.Issues = append(report.Issues, "Apply pending migrations.")
	}
	if len(report.Inspection.UnknownMigrations) > 0 {
		report.Issues = append(report.Issues, "Review migrations absent from the current configuration.")
	}
	return report, nil
}

// MigrationResult records the number of migrations applied, including before an error.
type MigrationResult struct {
	ID    string
	Count int
	Err   error
}

// MigrateBatch migrates distinct IDs in sorted order. It continues after tenant
// failures, returning their joined errors. Cancellation stops remaining work.
func (m *Manager) MigrateBatch(ctx context.Context, ids []string) (results []MigrationResult, err error) {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	for _, id := range ids {
		if e := ctx.Err(); e != nil {
			return results, errors.Join(err, e)
		}
		count, e := m.Migrate(ctx, id)
		results = append(results, MigrationResult{ID: id, Count: count, Err: e})
		if e != nil {
			err = errors.Join(err, fmt.Errorf("tenant %q: %w", id, e))
		}
		if ctx.Err() != nil {
			return results, errors.Join(err, ctx.Err())
		}
	}
	return results, err
}

// Checkpoint checkpoints a tenant's WAL while its managed handles are idle.
// External SQLite connections can prevent a complete checkpoint.
func (m *Manager) Checkpoint(ctx context.Context, id string) (err error) {
	defer func() { m.emit(id, "checkpoint", err) }()
	path, err := m.path(ctx, id)
	if err != nil {
		return err
	}
	return m.pool.exclusive(ctx, id, func() (err error) {
		if err = checkNotArchived(path); err != nil {
			return err
		}
		d, err := m.openDB(ctx, path, false)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, d.Close()) }()
		if err = verifyIdentity(ctx, d, id); err != nil {
			return err
		}
		var busy, log, checkpointed int
		if err = d.Pool().QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &log, &checkpointed); err != nil {
			return err
		}
		if busy != 0 {
			return fmt.Errorf("tenancy: WAL checkpoint busy (%d of %d frames checkpointed): %w", checkpointed, log, ErrBusy)
		}
		return nil
	})
}
