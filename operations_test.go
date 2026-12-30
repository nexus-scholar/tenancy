package tenancy_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
	"go.laravel.com/db"
)

func TestDoctorBatchAndCheckpoint(t *testing.T) {
	ctx := t.Context()
	m := lifecycleManager(t, []db.Migration{{Name: "items", Run: func(c context.Context) error { _, err := db.Exec(c, "CREATE TABLE items (id INTEGER)"); return err }}})
	report, err := m.Doctor(ctx, "missing")
	if err != nil || report.Exists || len(report.Issues) == 0 {
		t.Fatalf("missing report: %+v %v", report, err)
	}
	for _, id := range []string{"a", "b"} {
		if err := m.Provision(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	report, err = m.Doctor(ctx, "a")
	if err != nil || !report.Exists || len(report.Inspection.PendingMigrations) != 1 {
		t.Fatalf("pending report: %+v %v", report, err)
	}
	results, err := m.MigrateBatch(ctx, []string{"missing", "b", "a", "a"})
	if !errors.Is(err, os.ErrNotExist) || len(results) != 3 || results[0].ID != "a" || results[0].Count != 1 || results[1].ID != "b" || results[1].Count != 1 || results[2].ID != "missing" {
		t.Fatalf("batch: %+v %v", results, err)
	}
	if err := m.Checkpoint(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	err = m.Read(ctx, "a", func(scoped context.Context) error { return m.Checkpoint(scoped, "a") })
	if !errors.Is(err, tenancy.ErrScope) {
		t.Fatalf("nested checkpoint: %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	results, err = m.MigrateBatch(canceled, []string{"a"})
	if !errors.Is(err, context.Canceled) || len(results) != 0 {
		t.Fatalf("canceled batch: %+v %v", results, err)
	}
}

func TestConfiguredPragmas(t *testing.T) {
	cfg := tenancy.Config{Directory: t.TempDir(), Registry: tenancy.RegistryFunc(guardsAllow), Pragmas: tenancy.Pragmas{BusyTimeout: 37 * time.Millisecond, WALAutoCheckpoint: 23, Synchronous: tenancy.SynchronousFull}}
	m, err := tenancy.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(context.Background())
	if err = m.Provision(t.Context(), "a"); err != nil {
		t.Fatal(err)
	}
	err = m.Write(t.Context(), "a", func(c context.Context) error {
		for _, tc := range []struct {
			query string
			want  int
		}{{"PRAGMA busy_timeout", 37}, {"PRAGMA wal_autocheckpoint", 23}, {"PRAGMA synchronous", 2}} {
			got, err := db.SelectOne[int](c, tc.query)
			if err != nil {
				return err
			}
			if got != tc.want {
				t.Errorf("%s = %d, want %d", tc.query, got, tc.want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Pragmas.Synchronous = "OFF; DROP TABLE x"
	if _, err := tenancy.New(cfg); err == nil {
		t.Fatal("unsafe pragma accepted")
	}
}

func TestDoctorArchivedAndCheckpointBusy(t *testing.T) {
	ctx := t.Context()
	m := lifecycleManager(t, nil)
	if err := m.Provision(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- m.Read(ctx, "a", func(context.Context) error { close(entered); <-release; return nil })
	}()
	<-entered
	err := m.Checkpoint(ctx, "a")
	close(release)
	if readErr := <-done; readErr != nil {
		t.Fatal(readErr)
	}
	if !errors.Is(err, tenancy.ErrBusy) {
		t.Fatalf("checkpoint with lease: %v", err)
	}
	if err := m.Archive(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	report, err := m.Doctor(ctx, "a")
	if err != nil || !report.Archived || len(report.Issues) == 0 {
		t.Fatalf("archived report: %+v %v", report, err)
	}
}
