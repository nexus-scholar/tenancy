package tenancy

import (
	"context"
	"errors"
	"os"
	"sync/atomic"

	"go.laravel.com/db"
)

type handles struct {
	reader, writer *db.DB
	gate           chan struct{}
	file           os.FileInfo
	path           string
}

func (h *handles) close() error { return errors.Join(h.reader.Close(), h.writer.Close()) }

func (m *Manager) open(ctx context.Context, path, id string) (*handles, error) {
	if m.cfg.External == nil {
		if err := checkNotArchived(path); err != nil {
			return nil, err
		}
	}
	file, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if file.Size() == 0 {
		return nil, ErrIdentity
	}
	if m.cfg.External == nil {
		w, err := m.openDB(ctx, path, false)
		if err != nil {
			return nil, err
		}
		if err = verifyIdentity(ctx, w, id); err != nil {
			return nil, errors.Join(err, w.Close())
		}
		r, err := m.openDB(ctx, path, true)
		if err != nil {
			return nil, errors.Join(err, w.Close())
		}
		r.Pool().SetMaxOpenConns(m.cfg.ReadConnections)
		r.Pool().SetMaxIdleConns(m.cfg.ReadConnections)
		return &handles{reader: r, writer: w, gate: make(chan struct{}, 1), file: file, path: path}, nil
	}
	r, err := m.openDB(ctx, path, true)
	if err != nil {
		return nil, err
	}
	r.Pool().SetMaxOpenConns(1)
	r.Pool().SetMaxIdleConns(1)
	if err = m.cfg.External.Verify(ctx, id, r.Pool()); err != nil {
		return nil, errors.Join(err, r.Close())
	}
	w, err := m.openDB(ctx, path, false)
	if err != nil {
		return nil, errors.Join(err, r.Close())
	}
	w.Pool().SetMaxOpenConns(1)
	w.Pool().SetMaxIdleConns(1)
	info, statErr := os.Lstat(path)
	if statErr != nil {
		return nil, errors.Join(statErr, r.Close(), w.Close())
	}
	if !os.SameFile(file, info) {
		return nil, errors.Join(ErrIdentity, r.Close(), w.Close())
	}
	return &handles{reader: r, writer: w, gate: make(chan struct{}, 1), file: file, path: path}, nil
}

func (m *Manager) withHandles(ctx context.Context, id string, fn func(*handles) error) error {
	path, err := m.dataPath(ctx, id)
	if err != nil {
		return err
	}
	h, release, err := m.pool.acquire(ctx, id, func() (*handles, error) { return m.open(ctx, path, id) })
	if err != nil {
		return err
	}
	defer release()
	if m.cfg.External != nil {
		return fn(h)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !os.SameFile(h.file, info) || !info.Mode().IsRegular() || info.Size() == 0 {
		return ErrIdentity
	}
	return fn(h)
}

type scopeKey struct{}
type scope struct {
	manager  *Manager
	id       string
	handles  *handles
	writable bool
	ended    atomic.Bool
}

// Current reports the tenant ID during a scoped callback.
func Current(ctx context.Context) (string, bool) {
	s, _ := ctx.Value(scopeKey{}).(*scope)
	if s == nil || s.ended.Load() {
		return "", false
	}
	return s.id, true
}

// Read invokes fn with a read-only database. Inside an existing write scope
// it preserves that scope so uncommitted changes remain visible.
func (m *Manager) Read(ctx context.Context, id string, fn func(context.Context) error) error {
	return m.run(ctx, id, false, fn)
}

// Write serializes managed writes for this tenant until fn returns.
// It does not begin a transaction. Never retain a callback's context or handle.
func (m *Manager) Write(ctx context.Context, id string, fn func(context.Context) error) error {
	return m.run(ctx, id, true, fn)
}

// Transaction holds the writer slot through commit or rollback. Nested
// transactions on the same tenant use Laravel's savepoints.
func (m *Manager) Transaction(ctx context.Context, id string, fn func(context.Context) error) error {
	return m.Write(ctx, id, func(c context.Context) error { return db.Transaction(c, fn) })
}

func (m *Manager) run(ctx context.Context, id string, write bool, fn func(context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s, _ := ctx.Value(scopeKey{}).(*scope); s != nil {
		if s.ended.Load() || s.manager != m || s.id != id {
			return ErrScope
		}
		d := s.handles.reader
		if s.writable {
			d = s.handles.writer
		}
		if d.Within(ctx) != db.From(ctx) {
			return ErrScope
		}
		if s.writable || !write {
			return fn(ctx)
		}
		if db.InTransaction(ctx) {
			return ErrScope
		}
		return m.invoke(ctx, id, s.handles, true, fn)
	}
	return m.withHandles(ctx, id, func(h *handles) error { return m.invoke(ctx, id, h, write, fn) })
}

func (m *Manager) invoke(ctx context.Context, id string, h *handles, write bool, fn func(context.Context) error) error {
	d := h.reader
	if write {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case h.gate <- struct{}{}:
		}
		defer func() { <-h.gate }()
		d = h.writer
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if m.cfg.External != nil {
		if err := m.verifyExternal(ctx, id, h); err != nil {
			return err
		}
	}
	s := &scope{manager: m, id: id, handles: h, writable: write}
	defer s.ended.Store(true)
	return fn(d.Context(context.WithValue(ctx, scopeKey{}, s)))
}
