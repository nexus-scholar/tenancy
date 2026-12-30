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
	batch  int // Remaining shared leases before yielding to a waiting tenant.
}

type pool struct {
	mu       sync.Mutex
	limit    int
	entries  map[string]*poolEntry
	changed  chan struct{}
	closed   bool
	clock    uint64
	closeErr error
	waiters  []*poolWaiter
}

// admissionCohort limits how many leases can share a newly admitted tenant
// while an older waiter needs capacity. This bounds waiting and reduces churn.
const admissionCohort = 8

// drain identifies the one resident slot that must stop accepting new
// leases to make progress. Other tenants can still share their handles.
type poolWaiter struct{ drain *poolEntry }

func (p *pool) draining(e *poolEntry) bool {
	head := p.waiters[0]
	if head.drain == nil || head.drain.h == nil {
		head.drain = nil
		for _, candidate := range p.entries {
			if candidate.h != nil && (head.drain == nil || candidate.used < head.drain.used) {
				head.drain = candidate
			}
		}
	}
	if head.drain == e && e.batch > 0 {
		e.batch--
		return false
	}
	return head.drain == e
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
	var waiter *poolWaiter
	dequeue := func() {
		if waiter != nil {
			for i, w := range p.waiters {
				if w == waiter {
					p.waiters = append(p.waiters[:i], p.waiters[i+1:]...)
					waiter = nil
					p.signal()
					break
				}
			}
		}
	}
	defer dequeue()
	enqueue := func() {
		if waiter == nil {
			waiter = &poolWaiter{}
			p.waiters = append(p.waiters, waiter)
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if p.closed {
			return nil, ErrClosed
		}
		e := p.entries[id]
		if exclusive && e != nil && e.h != nil && e.leases > 0 {
			return nil, ErrBusy
		}
		// A request waiting for its own database to open or finish maintenance
		// must not hold up unrelated tenants. Queue only for pool capacity.
		if e != nil && e.h == nil {
			dequeue()
		} else if len(p.waiters) > 0 && p.waiters[0] != waiter && (e == nil || exclusive || p.draining(e)) {
			enqueue()
		} else if e != nil && !exclusive {
			e.leases++
			return e, nil
		} else {
			victim := id
			if e == nil {
				if len(p.entries) < p.limit {
					e = &poolEntry{}
					if waiter != nil && !exclusive {
						e.batch = admissionCohort
					}
					p.entries[id] = e
					return e, nil
				}
				victim = p.idleVictim()
			}
			if victim != "" {
				// The victim remains reserved while the driver closes. Let
				// other waiters claim independent slots in the meantime.
				batch := waiter != nil && !exclusive
				dequeue()
				if err := p.retire(victim, p.entries[victim]); err != nil {
					return nil, err
				}
				if !p.closed && ctx.Err() == nil && p.entries[id] == nil {
					e = &poolEntry{}
					if batch {
						e.batch = admissionCohort
					}
					p.entries[id] = e
					return e, nil
				}
				continue
			}
			enqueue()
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
		// An opener can panic (for example, in a driver). Release its
		// reservation during unwinding so shutdown and other tenants do not
		// wait forever for an opener that no longer exists.
		h, err := func() (h *handles, err error) {
			completed := false
			defer func() {
				if !completed {
					p.mu.Lock()
					delete(p.entries, id)
					p.signal()
					p.mu.Unlock()
				}
			}()
			h, err = open()
			completed = true
			return h, err
		}()
		if err == nil && h == nil {
			err = errors.New("tenancy: opener returned nil handles")
		}
		p.mu.Lock()
		if err == nil {
			err = ctx.Err()
		}
		if err == nil && p.closed {
			err = ErrClosed
		}
		if err != nil {
			if h != nil {
				e.h = h
				err = errors.Join(err, p.retire(id, e))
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
				p.retire(id, e)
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

// retire keeps the slot reserved during driver shutdown. Call with mu held.
// A slow SQLite close must not block leases on unrelated tenants.
func (p *pool) retire(id string, e *poolEntry) (err error) {
	h := e.h
	e.h = nil
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.entries, id)
		if p.closed && err != nil {
			p.closeErr = errors.Join(p.closeErr, err)
		}
		p.signal()
	}()
	return h.close()
}
func (p *pool) close(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	p.signal()
	for id, e := range p.entries {
		if e.h != nil && e.leases == 0 {
			p.retire(id, e)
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
