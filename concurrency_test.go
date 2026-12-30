package tenancy_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"go.laravel.com/db"
)

func TestConcurrencyTenantCounters(t *testing.T) {
	m := lifecycleManager(t, nil)
	ctx := context.Background()
	for _, id := range []string{"a", "b"} {
		if err := m.Provision(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := m.Write(ctx, id, func(c context.Context) error {
			_, err := db.Exec(c, "CREATE TABLE counters (value INTEGER NOT NULL)")
			if err != nil {
				return err
			}
			_, err = db.Exec(c, "INSERT INTO counters VALUES (0)")
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	const workers, iterations = 8, 20
	var wg sync.WaitGroup
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := "a"
			if i%2 == 1 {
				id = "b"
			}
			for j := 0; j < iterations; j++ {
				if err := m.Write(ctx, id, func(c context.Context) error {
					_, err := db.Exec(c, "UPDATE counters SET value = value + 1")
					return err
				}); err != nil {
					failures <- err
					return
				}
				if err := m.Read(ctx, id, func(c context.Context) error { _, err := db.Select[int](c, "SELECT value FROM counters"); return err }); err != nil {
					failures <- err
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	for _, id := range []string{"a", "b"} {
		if err := m.Read(ctx, id, func(c context.Context) error {
			rows, err := db.Select[int](c, "SELECT value FROM counters")
			if err == nil && (len(rows) != 1 || rows[0] != workers/2*iterations) {
				return fmt.Errorf("%s counter = %v", id, rows)
			}
			return err
		}); err != nil {
			t.Error(err)
		}
	}
}

func TestConcurrencyCanceledWriterWaiter(t *testing.T) {
	m := lifecycleManager(t, nil)
	ctx := context.Background()
	if err := m.Provision(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- m.Write(ctx, "a", func(context.Context) error { close(entered); <-release; return nil })
	}()
	<-entered
	wait, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	called := false
	err := m.Write(wait, "a", func(context.Context) error { called = true; return nil })
	close(release)
	if first := <-done; first != nil {
		t.Error(first)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiter = %v", err)
	}
	if called {
		t.Error("canceled waiter ran callback")
	}
	if err := m.Write(ctx, "a", func(context.Context) error { return nil }); err != nil {
		t.Errorf("writer after cancellation: %v", err)
	}
}

func TestConcurrencySnapshotExcludesRolledBackData(t *testing.T) {
	m := lifecycleManager(t, nil)
	ctx := context.Background()
	if err := m.Provision(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if err := m.Write(ctx, "a", func(c context.Context) error {
		_, err := db.Exec(c, "CREATE TABLE snapshot_values (value TEXT)")
		if err != nil {
			return err
		}
		_, err = db.Exec(c, "INSERT INTO snapshot_values VALUES ('committed')")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	txDone := make(chan error, 1)
	rollback := errors.New("rollback")
	go func() {
		txDone <- m.Transaction(ctx, "a", func(c context.Context) error {
			if _, err := db.Exec(c, "INSERT INTO snapshot_values VALUES ('uncommitted')"); err != nil {
				return err
			}
			close(started)
			<-release
			return rollback
		})
	}()
	<-started
	path := filepath.Join(t.TempDir(), "snapshot.sqlite")
	snapCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	snapErr := m.Snapshot(snapCtx, "a", path)
	close(release)
	if err := <-txDone; !errors.Is(err, rollback) {
		t.Fatalf("transaction: %v", err)
	}
	if err := snapErr; err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if err := m.Restore(ctx, "a", path); err != nil {
		t.Fatal(err)
	}
	if err := m.Read(ctx, "a", func(c context.Context) error {
		rows, err := db.Select[string](c, "SELECT value FROM snapshot_values")
		if err == nil && (len(rows) != 1 || rows[0] != "committed") {
			return fmt.Errorf("snapshot rows = %v", rows)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
