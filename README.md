# Laravel Go Tenant SQLite

One SQLite database per registered tenant for Laravel Go. Version 0.1.0 targets one application process on a local filesystem. Requires Go 1.27.5 and pins Laravel Go v0.7.0. No C compiler is needed for ordinary builds.

See [PHP compatibility and remaining gaps](PHP_COMPARISON.md) for the reviewed checkout. Changes under Unreleased in the changelog are not in the v0.1.0 archive.

## Start locally

Run the [workspace example](examples/workspace/main.go) from this checkout.

    go run ./examples/workspace

It creates a temporary registry entry, provisions the database, runs a migration, commits a project, prints [Field notes] and removes the temporary directory. For another module, use this local release via a replace directive pointing at the extracted repository root.

    go mod edit -require=github.com/nexus-scholar/laravel-go-tenant-sqlite@v0.1.0
    go mod edit -replace=github.com/nexus-scholar/laravel-go-tenant-sqlite=../laravel-go-tenant-sqlite

Import the package as tenancy. Run go mod tidy after adding the import.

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

MaxTenants defaults to 16. When all slots are busy callers wait until cancellation or release. Idle entries are evicted in order of last release. Each resident tenant has ReadConnections read-only slots (default 2) plus two writable slots for a managed writer and an independent snapshot. Temporary verification handles are separate. Keep migrations and restore outside active scopes. They require an idle tenant. Each migration has Laravel's own transaction semantics and earlier successful migrations may remain committed on failure.

## HTTP and jobs

Middleware(resolve, onError) returns standard net/http middleware. The resolver must return an authorized ID or an error. A nil error handler sends HTTP 500. Handlers use r.Context() for reads and pass it to Write or Transaction for updates. RunJob(ctx, id, fn) gives an already authorized job a fresh read scope. Both adapters reject an already scoped context with ErrScope to prevent inheriting write access. Use Read for deliberate same-tenant nesting. These are explicit adapters, with no automatic router or queue registration.

## Backups and recovery

Snapshot(ctx, id, destination) uses VACUUM INTO, verifies integrity and tenant identity, then publishes a new file without overwriting an existing one. Use an existing private backup directory outside the live root. Snapshot paths and restore inputs must come from trusted application configuration.

VerifySnapshot(ctx, id, source) checks integrity and identity on a temporary copy of an offline snapshot. It requires no manager and needs temporary disk space for the copy. Use trusted sources only.

Restore(ctx, id, source) requires an existing, idle target and an offline, trusted snapshot for that ID. It rejects the target itself and hard-link aliases as sources, rejects SQLite sidecars, verifies a staged copy and keeps the original as .rollback-*.sqlite beside the live file. Record and retain that file until the restored workspace is checked. To revert, call Restore again with that retained copy. Never remove SQLite sidecars manually to force a restore. Recovery is not a power-loss or multi-file atomicity guarantee. The central registry, authorization, migrations from other frameworks and external files are outside the snapshot.

## Operating limits

Use one manager and process per private directory on a local filesystem with SQLite locking, WAL and hard-link support. Filenames are SHA-256 digests of IDs. The reserved _tenancy_identity table binds files to IDs. Neither the filename nor this check authenticates untrusted backups. Do not mutate or replace live files externally. A separate process or writable pool bypasses managed admission. SQLite errors propagate without automatic retries. PHP export interchange and distributed coordination are outside this release.

## Validation

    go mod verify
    go vet ./...
    go test -shuffle=on -count=3 ./...
    go test -race ./...

The final command requires a supported race toolchain. The included CI workflow targets Windows and Linux. See [release notes](CHANGELOG.md).
