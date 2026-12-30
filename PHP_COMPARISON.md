# PHP and Go capability review

Compared the local Go v0.1.0 baseline (2fa3092) and the fixes in this checkout against PHP 49dd4e0. PHP src and config match the v1.1.0 tag. This is a source comparison and Go regression review. No PHP interoperability or runtime certification is implied.

| Area | PHP package | Go package after review |
| --- | --- | --- |
| Registry | Central tenant_databases records record path, status and lifecycle metadata. Activation checks status and path. | Registry.Exists is application supplied. Return false for any inactive ID. IDs map to hashed filenames and an internal identity row. No shared schema. |
| Creation and migration | Provisioning, batch commands, fresh and seed options, migration events | Explicit provisioning, pending Laravel Go migrations per tenant. No destructive reset, seeding or batch CLI. |
| Scopes | Named connection switching and restoration, including nested jobs | Go context leases and a per-tenant writer gate. Nested operations must use the same manager and tenant. HTTP and queued jobs require fresh entry contexts. |
| Recovery | Raw and ZIP backups, manifest exports, verification, import, recovery of missing or archived workspaces and registry updates | Raw SQLite snapshots, offline VerifySnapshot, existing-target restore and rollback copies. No PHP ZIP/manifest import. A raw PHP database does not carry the Go identity row. |
| Operations | Inspect, doctor, stats, archive, purge, commands, configurable pragmas and lifecycle events | No equivalent administrative suite. Go has bounded leases, configurable reader capacity and per-process write coordination. |

## Recommended order

1. Define registry status and recovery policy before adding missing-target restore. Keep ordinary reads and writes existing-only.
2. Add non-destructive inspection, health reporting and migration status before destructive administration.
3. Design a versioned transfer format with PHP fixtures, explicit identity mapping, schema checks and rollback. Do not open the same live files from both runtimes.
4. Add archive and purge only with explicit retention, authorization and confirmation contracts.

## Review evidence

Go source: manager.go, storage.go, scope.go, pool.go, middleware.go, recovery.go. Regression tests: boundary_test.go, lifecycle_regression_test.go and recovery_regression_test.go.

PHP source relative to the sibling checkout: src/Services/TenantManager.php, TenantConnectionManager.php, TenantDatabaseProvisioner.php, TenantDatabaseMigrator.php, TenantArtifacts.php, TenantRecovery.php and src/Console/Commands.

Windows amd64, Go 1.27.5. The 30 top-level tests passed in a three-run shuffled suite and a separate coverage run (84.3% package statements). Two race-instrumented repetitions passed. The local Zig helper supplied Windows synchronization imports and fixed the load address of the temporary race executable only, as for the original release. No system setting changed. Linux CI was not run.
