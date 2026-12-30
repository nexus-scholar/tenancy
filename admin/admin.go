// Package admin provides an embeddable tenant administration command dispatcher.
package admin

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
)

const usage = `Usage: tenantctl [global options] COMMAND [options] arguments

Commands:
  register ID                 Register an active tenant
  suspend ID | resume ID      Change access status
  status ID | stats           Show registry record or registry and pool counts
  provision ID | inspect ID | doctor ID | checkpoint ID
  snapshot ID FILE | verify ID FILE | export ID FILE
  import ID FILE | recover-missing ID FILE
  restore -confirm ID ID FILE Replace a tenant database
  archive ID | reactivate ID
  purge -confirm ID -min-age DURATION ID
  migrate ID | batch ID...    Run application-configured migrations (embedded only)

Confirmation values must exactly match the tenant ID. Durations use Go syntax,
e.g. 720h. Snapshot verification checks tenant identity and SQLite integrity.
`

// Run executes one command against the supplied application-owned manager and registry.
// Migration commands use the migrations configured in manager by the embedding application.
func Run(ctx context.Context, m *tenancy.Manager, r *tenancy.SQLRegistry, args []string, stdout, stderr io.Writer) error {
	if stdout == nil || stderr == nil {
		return errors.New("admin: output writers are required")
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, err := io.WriteString(stdout, usage)
		return err
	}
	if m == nil || r == nil {
		return errors.New("admin: manager and registry are required")
	}
	cmd := args[0]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	confirm := fs.String("confirm", "", "exact tenant ID confirmation")
	age := fs.Duration("min-age", 0, "minimum archive retention age, for example 720h")
	fs.Usage = func() { fmt.Fprintf(stderr, "%s\n", usage); fs.PrintDefaults() }
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	a := fs.Args()
	need := func(n int) error {
		if len(a) != n {
			return fmt.Errorf("admin: %s requires %d argument(s); see help", cmd, n)
		}
		return nil
	}
	output := func(v any) error { enc := json.NewEncoder(stdout); enc.SetIndent("", "  "); return enc.Encode(v) }
	switch cmd {
	case "stats":
		if err := need(0); err != nil {
			return err
		}
		s, err := r.Stats(ctx)
		if err != nil {
			return err
		}
		return output(struct {
			Registry any `json:"registry"`
			Pool     any `json:"pool"`
		}{s, m.Stats()})
	case "register", "suspend", "resume", "status", "provision", "inspect", "doctor", "checkpoint", "archive", "reactivate", "migrate":
		if err := need(1); err != nil {
			return err
		}
		id := a[0]
		switch cmd {
		case "register":
			return r.Register(ctx, id)
		case "suspend":
			return r.Suspend(ctx, id)
		case "resume":
			return r.Resume(ctx, id)
		case "status":
			v, e := r.Lookup(ctx, id)
			if e != nil {
				return e
			}
			return output(v)
		case "provision":
			return m.Provision(ctx, id)
		case "inspect":
			v, e := m.Inspect(ctx, id)
			if e != nil {
				return e
			}
			return output(v)
		case "doctor":
			v, e := m.Doctor(ctx, id)
			if e != nil {
				return e
			}
			return output(v)
		case "checkpoint":
			return m.Checkpoint(ctx, id)
		case "archive":
			return m.Archive(ctx, id)
		case "reactivate":
			return m.Reactivate(ctx, id)
		case "migrate":
			v, e := m.Migrate(ctx, id)
			if e != nil {
				return e
			}
			return output(v)
		}
	case "batch":
		if len(a) == 0 {
			return errors.New("admin: batch requires at least one tenant ID")
		}
		v, e := m.MigrateBatch(ctx, a)
		type result struct {
			ID    string
			Count int
			Error string
		}
		results := make([]result, 0, len(v))
		for _, item := range v {
			msg := ""
			if item.Err != nil {
				msg = item.Err.Error()
			}
			results = append(results, result{item.ID, item.Count, msg})
		}
		return errors.Join(e, output(results))
	case "purge":
		if err := need(1); err != nil {
			return err
		}
		if *confirm != a[0] || *confirm == "" {
			return errors.New("admin: purge requires -confirm exactly matching the tenant ID")
		}
		if *age <= 0 {
			return errors.New("admin: purge requires a positive -min-age")
		}
		return m.Purge(ctx, a[0], *confirm, *age)
	case "snapshot", "verify", "export", "import", "recover-missing", "restore":
		if err := need(2); err != nil {
			return err
		}
		id, path := a[0], a[1]
		switch cmd {
		case "snapshot":
			return m.Snapshot(ctx, id, path)
		case "verify":
			return tenancy.VerifySnapshot(ctx, id, path)
		case "export":
			return m.Export(ctx, id, path)
		case "import":
			return m.Import(ctx, id, path)
		case "recover-missing":
			return m.RecoverMissing(ctx, id, path)
		case "restore":
			if *confirm != id || *confirm == "" {
				return errors.New("admin: restore requires -confirm exactly matching the tenant ID")
			}
			return m.Restore(ctx, id, path)
		}
	}
	return fmt.Errorf("admin: unknown command %q; see help", cmd)
}
