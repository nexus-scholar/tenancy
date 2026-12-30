# tenancy

[![Go tests](https://github.com/nexus-scholar/tenancy/actions/workflows/test.yml/badge.svg)](https://github.com/nexus-scholar/tenancy/actions/workflows/test.yml)
[![Release](https://img.shields.io/github/v/release/nexus-scholar/tenancy)](https://github.com/nexus-scholar/tenancy/releases/latest)

**One SQLite database per tenant for Laravel Go.** Keep accounts and permissions in your application. Give each workspace its own database, limit how many stay open, and coordinate writes by tenant.

[Interactive demo](https://tenant.mouadh.info/go.html#demo) · [العربية](README.ar.md) · [CLI](admin/README.md) · [Laravel PHP](https://tenant.mouadh.info/) · [Release notes](CHANGELOG.md)

## Install

```sh
go get github.com/nexus-scholar/tenancy@v1.0.0
```

Requires Go 1.27.5 or later and uses Laravel Go v0.7.0. Ordinary builds need no C compiler. Use one application process per private local data directory.

## Read a workspace

Import `github.com/nexus-scholar/tenancy` and `go.laravel.com/db`. After your application authorizes access, use the callback context for every query.

```go
func titles(ctx context.Context, manager *tenancy.Manager, id string) ([]string, error) {
    var rows []string
    err := manager.Read(ctx, id, func(c context.Context) error {
        var err error
        rows, err = db.Select[string](c, "SELECT title FROM projects ORDER BY id")
        return err
    })
    return rows, err
}
```

Start with the [complete example](examples/workspace/main.go) for registration and migrations. If your application already manages its own files, see [existing databases](#existing-application-databases). To exchange workspaces with the PHP package, read the [compatibility guide](PHP_COMPARISON.md).

## Run the example

Run the [workspace example](examples/workspace/main.go) from this checkout.

    go run ./examples/workspace

It registers a workspace in central SQLite, provisions and migrates it, commits a project, exports and inspects the workspace, then imports an independent copy and prints [Field notes]. Temporary files are removed automatically.

## Lifecycle

1. Supply Config.Directory and a Registry or RegistryFunc backed by the central application database. Use stable, canonical, case-sensitive IDs. The registry answers whether an ID is eligible for access. Return false for inactive IDs. The application authenticates and authorizes users separately.
2. Create one Manager with New. Register the ID centrally, call Provision once, then Migrate. Handle errors independently. Provision uses a private staging directory and a no-overwrite hard link. Existing files return an error matching os.ErrExist. Access and migrations never provision missing files.
3. Use Read, Write or Transaction. Always pass the callback context to Laravel queries and models. Never save it, share it with background tasks, close the underlying pool or switch handles directly. Finish all database work before the callback returns.
4. Call Close with a shutdown deadline. New leases are rejected once shutdown starts. Outstanding callbacks can finish. Call Close again after a timeout to wait for completion.

~~~go
err := manager.Transaction(ctx, workspaceID, func(tx context.Context) error {
    _, err := db.Exec(tx, "INSERT INTO projects (title) VALUES (?)", title)
    return err
})
~~~

Read starts on a SQLite mode=ro handle. Write admits one managed writer per tenant and does not start a transaction. Transaction holds admission through commit or rollback. Nested same-tenant operations preserve the writable context, including Read inside Write. A nested Read is therefore not a privilege downgrade. An explicit Write can promote an ordinary Read. Changing tenants or managers within a scope returns ErrScope. Current reports the ID during a callback. The registry is checked on outer admission, not continuously during a lease.

MaxTenants defaults to 16. When all slots are busy, callers waiting for capacity queue in arrival order. The manager lets one resident slot drain so a stream of new leases cannot keep every slot busy. Other resident tenants can continue sharing their open handles. A tenant admitted after waiting can share its slot for up to eight extra leases when selected to drain. This limits bypass without promising a wall-clock deadline. This can increase database reopens under a mixed workload. Idle entries are evicted in order of last release. Each resident tenant has ReadConnections read-only slots (default 2) plus two writable slots for a managed writer and an independent snapshot. Temporary verification handles are separate. Keep migrations and restore outside active scopes. They require an idle tenant. Each migration has Laravel's own transaction semantics and earlier successful migrations may remain committed on failure.

## HTTP and jobs

Middleware(resolve, onError) returns standard net/http middleware. The resolver must return an authorized ID or an error. A nil error handler sends HTTP 500. Handlers use r.Context() for reads and pass it to Write or Transaction for updates. RunJob(ctx, id, fn) gives an already authorized job a fresh read scope. Both adapters reject an already scoped context with ErrScope to prevent inheriting write access. Use Read for deliberate same-tenant nesting. These are explicit adapters, with no automatic router or queue registration.

## Backups and recovery

Snapshot(ctx, id, destination) uses VACUUM INTO, verifies integrity and tenant identity, then publishes a new file without overwriting an existing one. Use an existing private backup directory outside the live root. Snapshot paths and restore inputs must come from trusted application configuration.

VerifySnapshot(ctx, id, source) checks integrity and identity on a temporary copy of an offline snapshot. It requires no manager and needs temporary disk space for the copy. Use trusted sources only.

Restore(ctx, id, source) requires an existing, idle target and an offline, trusted snapshot for that ID. It rejects the target itself and hard-link aliases as sources, rejects SQLite sidecars, verifies a staged copy and keeps the original as .rollback-*.sqlite beside the live file. Record and retain that file until the restored workspace is checked. To revert, call Restore again with that retained copy. Never remove SQLite sidecars manually to force a restore. Recovery is not a power-loss or multi-file atomicity guarantee. The central registry, authorization, migrations from other frameworks and external files are outside the snapshot.

## Operating limits

Use one manager and process per private directory on a local filesystem with SQLite locking, WAL and hard-link support. Filenames are SHA-256 digests of IDs. The reserved _tenancy_identity table binds files to IDs. Neither the filename nor this check authenticates untrusted backups. Do not mutate or replace live files externally. A separate process or writable pool bypasses managed admission. SQLite errors propagate without automatic retries. Portable ZIP transfer is supported within the limits below. Cross-process coordination is outside this release.

## Registry and diagnostics

The existing Registry interface is unchanged. For a persistent SQLite registry, pass an application-owned *sql.DB to NewSQLRegistry(ctx, central). It creates _tenancy_registry if absent. Keep central.sqlite outside the private tenant directory. Close the manager before closing the central pool. If using an in-memory central database, keep one open connection or use a shared-memory DSN.

- Register(ctx, id) inserts an active record and returns ErrDuplicateTenant for a duplicate. Registration and file creation are independent. Retry provisioning after a failure without registering again.
- Lookup(ctx, id) reports ID, status, creation time and last update in UTC. Suspend and Resume change eligibility for new operations. Existing work and operations that already passed the admission check may finish. Suspension neither deletes files nor interrupts transactions.
- registry.Stats(ctx) counts active and suspended records. manager.Stats() counts resident, idle and reserved tenant slots and leases. These are different populations.
- manager.Inspect(ctx, id) checks an idle, registered tenant. It returns size, SQLite quick-check results, application tables, applied, pending and unknown migration names. An active lease returns ErrBusy, and a missing file returns an error matching os.ErrNotExist. Retiring idle handles may checkpoint WAL. Inspection never applies migrations.

## Choosing a recovery operation

| Input and intended result | Operation |
| --- | --- |
| Raw Go snapshot, replace an existing idle database and retain its previous contents | Restore(ctx, id, path) |
| Raw Go snapshot, registered ID with missing file | RecoverMissing(ctx, id, path) |
| Portable ZIP, registered ID matches the manifest and has no file | Import(ctx, id, path) |
| Portable ZIP, explicitly authorized independent destination with no file | ImportAs(ctx, expectedSourceID, targetID, path) |

RecoverMissing and imports never replace existing databases. They stage and verify a private copy beside the destination, reject pending SQLite journals and publish with a no-overwrite hard link. If a database goes missing, recover it before attempting to provision an empty replacement. Do not manually delete SQLite journals. A suspended target must be explicitly resumed before recovery.

## Portable workspace exports

Use manager.Export(ctx, id, path) to publish a new tenant-sqlite/v1 ZIP. VerifyExport(ctx, path) returns an ExportManifest after checking the exact archive layout, byte count, SHA-256, SQLite integrity and any embedded Go identity. Checksums detect corruption but cannot establish authorship. Use trusted exports only. Files are unencrypted and include all database rows.

Only manifest.json and database.sqlite are accepted. The manifest is limited to 64 KiB, the database to 1 GiB and the archive to 1 GiB plus 1 MiB. Allow free space for staging in the OS temporary directory and beside the target. ImportAs binds the destination identity but does not rewrite application data, migration history or references to external systems. Authorize both workspaces and review application schema compatibility before running any migrations.

The PHP package may omit the Go identity table. Import creates that table on the staged copy. A conflicting embedded identity is rejected. See [the compatibility matrix](PHP_COMPARISON.md).

## Existing application databases

For an application that already owns its files and catalog, set Config.External. Leave this field nil for the standard hashed filenames, package identity table and managed lifecycle.

~~~go
manager, err := tenancy.New(tenancy.Config{
    Directory: dataRoot,
    Registry:  tenancy.RegistryFunc(activeWorkspace),
    External: &tenancy.ExternalConfig{
        Resolve: resolveWorkspace,
        Verify:  verifyWorkspace,
    },
})
~~~

Supply three concurrent-safe functions. The application must authorize the user before requesting a workspace.

- activeWorkspace(ctx, id) returns (bool, error) from the central catalog.
- resolveWorkspace(ctx, id) returns (string, error) with a verified path relative to the existing root. Reject inactive records. Construct the path from trusted catalog data.
- verifyWorkspace(ctx, id, target) returns error. Use the supplied read-only *sql.DB to compare the actual workspace identity and ownership receipt with the catalog. Reject a mismatch or failed lookup.

Use Read, Write or Transaction with the resulting manager. Each external pool has one reader connection and one writer connection. They preserve the existing journal mode. The manager checks the binding again before the callback, including after waiting for the writer. Coordinate all writers through one manager. Quiesce and close it before moving or replacing files, then construct a new manager. Keep the root private and stable. A callback already running can finish even if the catalog later changes.

Leave Migrations empty. The application retains responsibility for schema, integrity policy, backup, recovery and lifecycle. Managed maintenance calls return ErrExternalOperation. External mode creates no workspace files or schema. See [the catalog test](external_test.go).

## Administration

Install the optional CLI with `go install github.com/nexus-scholar/tenancy/cmd/tenantctl@v1.0.0`.

Build with `go build ./cmd/tenantctl`. Stop the application before using a separate CLI process on its directory. Use [admin.Run](admin/README.md) inside a running application with its existing manager and registry. Standalone stats describe the CLI process. Only the embedded dispatcher can apply application migrations.

- `MigrateBatch(ctx, ids)` sorts and deduplicates IDs, continues after tenant failures and stops on cancellation. Check both the per-tenant results and the joined error. Successful migrations stay committed.
- `Doctor` distinguishes missing, archived and live workspaces. Review Issues even when the error is nil. `Checkpoint` requests a truncating WAL checkpoint. Both require an idle tenant.
- `Archive` retains an idle database under its hashed name with an .archived suffix. `Reactivate` returns it to service. An archive blocks ordinary access, provisioning, imports and recovery. Registry suspension is independent. Resume a suspended record before maintenance.
- `Purge(ctx, id, confirmID, minAge)` permanently deletes only a verified archive. It requires the exact ID and a positive duration measured from the archive file modification time. Protect file timestamps and set a minimum age in your application. Purge leaves the registry record and external backups intact. If both names exist after an interruption, stop and reconcile the files before proceeding.

Set `Config.Pragmas` to configure BusyTimeout in whole milliseconds, WALAutoCheckpoint in pages and Synchronous (NORMAL, FULL or EXTRA). Zero values preserve driver defaults. Set `Config.OnEvent` to a concurrency-safe function accepting a tenancy.Event. It runs synchronously after maintenance and receives TenantID, Operation and Err. Keep it short and avoid recursive operations. Batch migrations emit one result per attempted tenant.

Use `manager.QueueMiddleware(trustedID)` in a Laravel Go job middleware chain. The callback receives a read scope and can request an explicit managed write. Run `go run ./examples/memory` to check [Laravel AI conversation isolation](examples/memory/main.go) for the same user across two workspaces without calling a model.

## Validation

    go mod verify
    go vet ./...
    go test -shuffle=on -count=3 ./...
    go test -race ./...

The final command requires a supported race toolchain. The included CI workflow targets Windows and Linux. See [release notes](CHANGELOG.md).
