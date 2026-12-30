// tenantctl operates on an explicitly selected local tenant root and registry.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	tenancy "github.com/nexus-scholar/laravel-go-tenant-sqlite"
	"github.com/nexus-scholar/laravel-go-tenant-sqlite/admin"
	_ "modernc.org/sqlite"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() (err error) {
	fs := flag.NewFlagSet("tenantctl", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	root := fs.String("root", os.Getenv("TENANT_ROOT"), "tenant database directory (or TENANT_ROOT)")
	registryPath := fs.String("registry", os.Getenv("TENANT_REGISTRY"), "SQLite registry file (or TENANT_REGISTRY)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: tenantctl -root DIRECTORY -registry FILE COMMAND [options] arguments")
		fs.PrintDefaults()
		_ = admin.Run(context.Background(), nil, nil, []string{"help"}, os.Stderr, os.Stderr)
	}
	if e := fs.Parse(os.Args[1:]); e != nil {
		if errors.Is(e, flag.ErrHelp) {
			return nil
		}
		return e
	}
	args := fs.Args()
	if len(args) == 0 || args[0] == "help" {
		fs.Usage()
		return nil
	}
	if strings.TrimSpace(*root) == "" || strings.TrimSpace(*registryPath) == "" {
		return errors.New("tenantctl: explicit -root and -registry (or TENANT_ROOT and TENANT_REGISTRY) are required")
	}
	if args[0] == "migrate" || args[0] == "batch" {
		return errors.New("tenantctl: migrations are application-defined; embed admin.Run with a configured manager")
	}
	ctx := context.Background()
	central, e := sql.Open("sqlite", *registryPath)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, central.Close()) }()
	registry, e := tenancy.NewSQLRegistry(ctx, central)
	if e != nil {
		return e
	}
	manager, e := tenancy.New(tenancy.Config{Directory: *root, Registry: registry})
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, manager.Close(context.Background())) }()
	return admin.Run(ctx, manager, registry, args, os.Stdout, os.Stderr)
}
