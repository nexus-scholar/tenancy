package tenancy

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"go.laravel.com/db"
)

// TestContentionEvictionIsolation exercises simultaneous transactions while the
// number of tenant databases exceeds the resident pool capacity.
func TestContentionEvictionIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	const tenants, perTenant, writes, limit = 4, 2, 12, 2
	m, err := New(Config{Directory: t.TempDir(), MaxTenants: limit, Registry: RegistryFunc(func(context.Context, string) (bool, error) { return true, nil })})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := m.Close(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	for i := 0; i < tenants; i++ {
		id := fmt.Sprintf("tenant-%d", i)
		if err := m.Provision(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := m.Write(ctx, id, func(c context.Context) error {
			_, e := db.Exec(c, "CREATE TABLE records (owner TEXT NOT NULL)")
			return e
		}); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	failures := make(chan error, tenants*perTenant)
	var wg sync.WaitGroup
	for i := 0; i < tenants; i++ {
		id := fmt.Sprintf("tenant-%d", i)
		for w := 0; w < perTenant; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for j := 0; j < writes; j++ {
					if err := m.Transaction(ctx, id, func(c context.Context) error {
						_, e := db.Exec(c, "INSERT INTO records(owner) VALUES (?)", id)
						return e
					}); err != nil {
						failures <- fmt.Errorf("%s write: %w", id, err)
						return
					}
					s := m.Stats()
					if s.Active+s.Idle+s.Reserved > limit {
						failures <- fmt.Errorf("pool exceeded capacity: %+v", s)
						return
					}
				}
			}()
		}
	}
	close(start)
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	for i := 0; i < tenants; i++ {
		id := fmt.Sprintf("tenant-%d", i)
		err := m.Read(ctx, id, func(c context.Context) error {
			owners, e := db.Select[string](c, "SELECT owner FROM records")
			if e != nil {
				return e
			}
			if len(owners) != perTenant*writes {
				return fmt.Errorf("%s count %d", id, len(owners))
			}
			for _, owner := range owners {
				if owner != id {
					return fmt.Errorf("%s received row owned by %s", id, owner)
				}
			}
			return nil
		})
		if err != nil {
			t.Error(err)
		}
	}
}

func TestWaitingTenantGetsCapacityBeforeLaterHotRequests(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m, err := New(Config{Directory: t.TempDir(), MaxTenants: 1, Registry: RegistryFunc(func(context.Context, string) (bool, error) { return true, nil })})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = m.Close(context.Background()) }()
	for _, id := range []string{"hot", "cold"} {
		if err := m.Provision(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	hotEntered := make(chan struct{})
	hotRelease := make(chan struct{})
	hotDone := make(chan error, 1)
	go func() {
		hotDone <- m.Read(ctx, "hot", func(context.Context) error {
			close(hotEntered)
			select {
			case <-hotRelease:
			case <-ctx.Done():
				return ctx.Err()
			}
			return nil
		})
	}()
	<-hotEntered
	coldEntered := make(chan struct{})
	coldRelease := make(chan struct{})
	coldDone := make(chan error, 1)
	go func() {
		coldDone <- m.Read(ctx, "cold", func(context.Context) error {
			close(coldEntered)
			select {
			case <-coldRelease:
			case <-ctx.Done():
				return ctx.Err()
			}
			return nil
		})
	}()
	waitQueue := func(n int) {
		t.Helper()
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			m.pool.mu.Lock()
			waiting := len(m.pool.waiters)
			m.pool.mu.Unlock()
			if waiting >= n {
				return
			}
			select {
			case <-ticker.C:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	waitQueue(1)
	lateEntered := make(chan struct{})
	lateDone := make(chan error, 1)
	go func() { lateDone <- m.Read(ctx, "hot", func(context.Context) error { close(lateEntered); return nil }) }()
	waitQueue(2)
	select {
	case <-lateEntered:
		t.Fatal("late hot request bypassed waiting tenant")
	default:
	}
	close(hotRelease)
	if err := <-hotDone; err != nil {
		t.Fatal(err)
	}
	select {
	case <-coldEntered:
	case <-ctx.Done():
		t.Fatal("cold request was starved")
	}
	select {
	case <-lateEntered:
		t.Fatal("late request bypassed active cold lease")
	default:
	}
	close(coldRelease)
	if err := <-coldDone; err != nil {
		t.Fatal(err)
	}
	if err := <-lateDone; err != nil {
		t.Fatal(err)
	}
}

func TestCanceledAdmissionUnblocksFollowingTenant(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m, err := New(Config{Directory: t.TempDir(), MaxTenants: 1, Registry: RegistryFunc(func(context.Context, string) (bool, error) { return true, nil })})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = m.Close(context.Background()) }()
	for _, id := range []string{"a", "b"} {
		if err := m.Provision(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- m.Read(ctx, "a", func(context.Context) error {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
			return nil
		})
	}()
	<-entered
	waiting, cancelWait := context.WithCancel(ctx)
	result := make(chan error, 1)
	go func() {
		result <- m.Read(waiting, "b", func(context.Context) error { t.Error("canceled callback ran"); return nil })
	}()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		m.pool.mu.Lock()
		n := len(m.pool.waiters)
		m.pool.mu.Unlock()
		if n == 1 {
			break
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	cancelWait()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	called := false
	if err := m.Read(ctx, "a", func(context.Context) error { called = true; return nil }); err != nil || !called {
		t.Fatalf("following request: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// A cold tenant needs one slot. It must not serialize all other resident
// tenants while that slot drains.
func TestCapacityWaitAllowsIndependentResident(t *testing.T) {
	p := newPool(2)
	a, b := &poolEntry{h: &handles{}, leases: 1, used: 1}, &poolEntry{h: &handles{}, leases: 1, used: 2}
	p.entries["old"], p.entries["recent"] = a, b
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := p.reserve(ctx, "new", false); done <- err }()
	for {
		p.mu.Lock()
		queued := len(p.waiters) > 0
		p.mu.Unlock()
		if queued {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	got, err := p.reserve(ctx, "recent", false)
	if err != nil || got != b {
		t.Fatalf("independent lease blocked: %v", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// A freshly admitted tenant may share a bounded cohort while another waits.
func TestAdmissionCohortIsBounded(t *testing.T) {
	p := newPool(1)
	active := &poolEntry{h: &handles{}, leases: 1, batch: admissionCohort}
	p.entries["active"] = active
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cold := make(chan error, 1)
	go func() { _, err := p.reserve(ctx, "cold", false); cold <- err }()
	deadline := time.After(3 * time.Second)
	for {
		p.mu.Lock()
		n := len(p.waiters)
		p.mu.Unlock()
		if n == 1 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("cold tenant did not queue")
		case <-time.After(time.Millisecond):
		}
	}
	for i := 0; i < admissionCohort; i++ {
		entry, err := p.reserve(ctx, "active", false)
		if err != nil || entry != active {
			t.Fatalf("cohort lease %d: %v", i, err)
		}
	}
	ninth := make(chan error, 1)
	go func() { _, err := p.reserve(ctx, "active", false); ninth <- err }()
	for {
		p.mu.Lock()
		n := len(p.waiters)
		p.mu.Unlock()
		if n == 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatal("unbounded admission bypassed queued tenant")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	if err := <-cold; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := <-ninth; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
