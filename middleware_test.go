package tenancy

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.laravel.com/db"
)

func middlewareTestManager(t *testing.T) *Manager {
	t.Helper()
	m, err := New(Config{Directory: t.TempDir(), Registry: RegistryFunc(func(context.Context, string) (bool, error) { return true, nil }), Migrations: []db.Migration{{Name: "001_values", Run: func(ctx context.Context) error {
		_, err := db.Exec(ctx, "CREATE TABLE tenant_values (value TEXT NOT NULL)")
		return err
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(context.Background()); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	for _, id := range []string{"alpha", "beta"} {
		if err := m.Provision(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Migrate(context.Background(), id); err != nil {
			t.Fatal(err)
		}
		if err := m.Write(context.Background(), id, func(ctx context.Context) error {
			_, err := db.Exec(ctx, "INSERT INTO tenant_values VALUES (?)", id)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func TestMiddlewareScopesRequestsAndReportsErrors(t *testing.T) {
	m := middlewareTestManager(t)
	denied := errors.New("denied")
	calls := 0
	handler := m.Middleware(func(r *http.Request) (string, error) {
		id := r.Header.Get("Tenant")
		if id == "denied" {
			return "", denied
		}
		return id, nil
	}, func(w http.ResponseWriter, r *http.Request, err error) {
		calls++
		http.Error(w, err.Error(), http.StatusForbidden)
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, ok := Current(r.Context())
		if !ok {
			t.Error("missing tenant context")
		}
		values, err := db.Select[string](r.Context(), "SELECT value FROM tenant_values")
		if err != nil {
			t.Error(err)
			return
		}
		if len(values) != 1 || values[0] != id {
			t.Errorf("tenant %q saw %v", id, values)
		}
		if _, err := db.Exec(r.Context(), "INSERT INTO tenant_values VALUES ('bad')"); err == nil {
			t.Error("HTTP scope allowed write")
		}
		_, _ = w.Write([]byte(id))
	}))
	for _, id := range []string{"alpha", "beta"} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Tenant", id)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != id {
			t.Errorf("%s: %d %q", id, rec.Code, rec.Body.String())
		}
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Tenant", "denied")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || calls != 1 {
		t.Fatalf("denied: status %d, error calls %d", rec.Code, calls)
	}
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Tenant", "missing")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || calls != 2 {
		t.Fatalf("missing: status %d, error calls %d", rec.Code, calls)
	}
}

func TestRunJobScopesSequentialJobsAndPropagatesFailure(t *testing.T) {
	m := middlewareTestManager(t)
	sentinel := errors.New("job failed")
	for _, id := range []string{"alpha", "beta", "alpha"} {
		err := m.RunJob(context.Background(), id, func(ctx context.Context) error {
			current, ok := Current(ctx)
			if !ok || current != id {
				t.Errorf("Current = %q, %v; want %q", current, ok, id)
			}
			values, err := db.Select[string](ctx, "SELECT value FROM tenant_values")
			if err != nil {
				return err
			}
			if len(values) != 1 || values[0] != id {
				t.Errorf("job %s saw %v", id, values)
			}
			if _, err := db.Exec(ctx, "INSERT INTO tenant_values VALUES ('bad')"); err == nil {
				t.Error("job scope allowed write")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("job %s: %v", id, err)
		}
	}
	if err := m.RunJob(context.Background(), "alpha", func(context.Context) error { return sentinel }); !errors.Is(err, sentinel) {
		t.Errorf("job error = %v, want sentinel", err)
	}
	if err := m.RunJob(context.Background(), "beta", func(ctx context.Context) error {
		values, err := db.Select[string](ctx, "SELECT value FROM tenant_values")
		if err == nil && (len(values) != 1 || values[0] != "beta") {
			t.Errorf("job after failure saw %v", values)
		}
		return err
	}); err != nil {
		t.Fatalf("job after failure: %v", err)
	}
}
