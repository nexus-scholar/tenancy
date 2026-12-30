package tenancy_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"testing"
	"time"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
	"go.laravel.com/db"
)

// TestAbruptProcessRecovery kills an owned helper after confirmed commits and
// while a transaction has an uncommitted write. Both workspaces must recover.
func TestAbruptProcessRecovery(t *testing.T) {
	if dir := os.Getenv("TENANCY_CRASH_TEST_DIR"); dir != "" {
		crashRecoveryChild(t, dir)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	dir := t.TempDir()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAbruptProcessRecovery$", "-test.timeout=40s")
	cmd.Env = append(os.Environ(), "TENANCY_CRASH_TEST_DIR="+dir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	ready := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if scanner.Text() == "TENANCY_CRASH_READY" {
				ready <- true
				return
			}
		}
		ready <- false
	}()
	select {
	case ok := <-ready:
		if !ok {
			_ = cmd.Wait()
			t.Fatalf("child exited before its transaction was ready: %s", stderr.String())
		}
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("child did not become ready: %v; %s", ctx.Err(), stderr.String())
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("helper exited normally instead of being terminated")
	}

	m := crashRecoveryManager(t, dir)
	defer func() {
		if err := m.Close(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	for _, id := range []string{"alpha", "beta"} {
		inspection, err := m.Inspect(ctx, id)
		if err != nil || !reflect.DeepEqual(inspection.QuickCheck, []string{"ok"}) {
			t.Fatalf("%s integrity: %+v, %v", id, inspection, err)
		}
		checkCrashRows(t, ctx, m, id, []string{id + "-committed"})
		if err := m.Transaction(ctx, id, func(c context.Context) error {
			_, err := db.Exec(c, "INSERT INTO crash_values(value) VALUES (?)", id+"-after")
			return err
		}); err != nil {
			t.Fatalf("%s write after recovery: %v", id, err)
		}
		checkCrashRows(t, ctx, m, id, []string{id + "-after", id + "-committed"})
	}
}

func crashRecoveryManager(t *testing.T, dir string) *tenancy.Manager {
	t.Helper()
	m, err := tenancy.New(tenancy.Config{
		Directory: dir,
		Registry: tenancy.RegistryFunc(func(_ context.Context, id string) (bool, error) {
			return id == "alpha" || id == "beta", nil
		}),
		MaxTenants: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func crashRecoveryChild(t *testing.T, dir string) {
	t.Helper()
	ctx := context.Background()
	m := crashRecoveryManager(t, dir)
	for _, id := range []string{"alpha", "beta"} {
		if err := m.Provision(ctx, id); err != nil {
			t.Fatal(err)
		}
		if err := m.Write(ctx, id, func(c context.Context) error {
			_, err := db.Exec(c, "CREATE TABLE crash_values(value TEXT NOT NULL)")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := m.Transaction(ctx, id, func(c context.Context) error {
			_, err := db.Exec(c, "INSERT INTO crash_values(value) VALUES (?)", id+"-committed")
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	err := m.Transaction(ctx, "alpha", func(c context.Context) error {
		if _, err := db.Exec(c, "INSERT INTO crash_values(value) VALUES ('uncommitted')"); err != nil {
			return err
		}
		fmt.Println("TENANCY_CRASH_READY")
		for {
			time.Sleep(time.Hour)
		}
	})
	t.Fatalf("child transaction unexpectedly returned: %v", err)
}

func checkCrashRows(t *testing.T, ctx context.Context, m *tenancy.Manager, id string, want []string) {
	t.Helper()
	err := m.Read(ctx, id, func(c context.Context) error {
		got, err := db.Select[string](c, "SELECT value FROM crash_values ORDER BY value")
		if err == nil && !reflect.DeepEqual(got, want) {
			t.Errorf("%s rows = %v, want %v", id, got, want)
		}
		return err
	})
	if err != nil {
		t.Fatalf("%s read: %v", id, err)
	}
}
