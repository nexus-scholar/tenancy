package tenancy

import (
	"context"
	"errors"
	"sync"
)

// An entry with nil handles reserves capacity during open or maintenance.
// Only idle entries are eligible for eviction. All fields are guarded by mu.
type poolEntry struct {
	h      *handles
	leases int
	used   uint64
}

type pool struct {
	mu       sync.Mutex
	limit    int
	entries  map[string]*poolEntry
	changed  chan struct{}
	closed   bool
	clock    uint64
	closeErr error
}

func newPool(limit int) *pool {
	return &pool{limit: limit, entries: make(map[string]*poolEntry), changed: make(chan struct{})}
}

func (p *pool) signal() {
	close(p.changed)
	p.changed = make(chan struct{})
}

func (p *pool) idleVictim() string {
	var id string
	for key, e := range p.entries {
		if e.h != nil && e.leases == 0 && (id == "" || e.used < p.entries[id].used) {
			id = key
		}
	}
	return id
}

// reserve returns a live lease or a reservation owned by the caller. A
// maintenance operation fails fast when another callback owns the tenant.
func (p *pool) reserve(ctx context.Context, id string, exclusive bool) (*poolEntry, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if p.closed {
			return nil, ErrClosed
		}
		e := p.entries[id]
		if e != nil && e.h != nil {
			if !exclusive {
				e.leases++
				return e, nil
			}
			if e.leases > 0 {
				return nil, ErrBusy
			}
		}
		victim := ""
		switch {
		case e != nil && e.h != nil:
			victim = id
		case e == nil && len(p.entries) < p.limit:
			e = &poolEntry{}
			p.entries[id] = e
			return e, nil
		case e == nil:
			victim = p.idleVictim()
		}
		if victim != "" {
			old := p.entries[victim]
			delete(p.entries, victim)
			err := old.h.close()
			p.signal()
			if err != nil {
				return nil, err
			}
			continue
		}
		changed := p.changed
		p.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-changed:
		}
		p.mu.Lock()
	}
}

func (p *pool) acquire(ctx context.Context, id string, open func() (*handles, error)) (*handles, func(), error) {
	e, err := p.reserve(ctx, id, false)
	if err != nil {
		return nil, nil, err
	}
	if e.h == nil {
		h, err := open()
		p.mu.Lock()
		if err == nil {
			err = ctx.Err()
		}
		if err == nil && p.closed {
			err = ErrClosed
		}
		if err != nil {
			if h != nil {
				err = errors.Join(err, h.close())
			}
			delete(p.entries, id)
		} else {
			e.h = h
			e.leases = 1
		}
		p.signal()
		p.mu.Unlock()
		if err != nil {
			return nil, nil, err
		}
	}
	return e.h, sync.OnceFunc(func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		e.leases--
		if e.leases == 0 {
			p.clock++
			e.used = p.clock
			if p.closed {
				p.drop(id, e)
			}
			p.signal()
		}
	}), nil
}

func (p *pool) exclusive(ctx context.Context, id string, fn func() error) error {
	if _, err := p.reserve(ctx, id, true); err != nil {
		return err
	}
	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.entries, id)
		p.signal()
	}()
	return fn()
}

func (p *pool) drop(id string, e *poolEntry) {
	delete(p.entries, id)
	p.closeErr = errors.Join(p.closeErr, e.h.close())
}

func (p *pool) close(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.signal()
	for id, e := range p.entries {
		if e.h != nil && e.leases == 0 {
			p.drop(id, e)
		}
	}
	for len(p.entries) > 0 {
		if err := ctx.Err(); err != nil {
			return errors.Join(p.closeErr, err)
		}
		changed := p.changed
		p.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-changed:
		}
		p.mu.Lock()
	}
	return p.closeErr
}
