package tenancy

import (
	"context"
	"errors"
	"testing"
)

func TestMaintenanceEventsAndArchiveGuards(t *testing.T) {
	ctx := t.Context()
	m := middlewareTestManager(t)
	var events []Event
	m.cfg.OnEvent = func(e Event) { events = append(events, e) }
	if err := m.Archive(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	if err := m.Read(ctx, "alpha", func(context.Context) error { return nil }); !errors.Is(err, ErrArchived) {
		t.Fatal(err)
	}
	_, migration := m.Migrate(ctx, "alpha")
	for _, err := range []error{migration, m.Provision(ctx, "alpha"), m.RecoverMissing(ctx, "alpha", "missing"), m.Restore(ctx, "alpha", "missing"), m.Import(ctx, "alpha", "missing"), m.Checkpoint(ctx, "alpha")} {
		if !errors.Is(err, ErrArchived) {
			t.Fatalf("archive bypass: %v", err)
		}
	}
	if err := m.Reactivate(ctx, "alpha"); err != nil {
		t.Fatal(err)
	}
	if len(events) != 8 {
		t.Fatal(events)
	}
	for i, name := range []string{"archive", "migrate", "provision", "recover_missing", "restore", "import", "checkpoint", "reactivate"} {
		e := events[i]
		if e.TenantID != "alpha" || e.Operation != name || errors.Is(e.Err, ErrArchived) != (i > 0 && i < 7) {
			t.Fatal(e)
		}
	}
}

func TestQueueScope(t *testing.T) {
	m := middlewareTestManager(t)
	stop := errors.New("retry")
	var saved context.Context
	err := m.QueueMiddleware("alpha")(t.Context(), func(ctx context.Context) error {
		saved = ctx
		if id, ok := Current(ctx); !ok || id != "alpha" {
			t.Fatal(id)
		}
		if err := m.QueueMiddleware("beta")(ctx, func(context.Context) error { return nil }); !errors.Is(err, ErrScope) {
			t.Fatal(err)
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if _, ok := Current(saved); ok {
		t.Fatal("job scope survived return")
	}
}
