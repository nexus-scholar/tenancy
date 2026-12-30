# PHP and Go compatibility

Go v1.0.0 was checked locally against PHP commit f63de5e for the transfer fixture. The capability matrix uses PHP v1.1.0 as its baseline. The portable artifact boundary is a ZIP containing manifest.json and database.sqlite. The applications never share a live file or a central registry.

## Verified transfer

The optional TestPHPWorkspaceRoundTrip invokes the installed PHP TenantArtifacts service. PHP exports an SQLite database containing an Arabic note. Go verifies and imports the ZIP, reads and extends the workspace, and exports it again. PHP stages and verifies the returned ZIP and checks the tenant key and both rows. See [the Go test](import_test.go) and [PHP fixture](testdata/interop.php).

To reproduce with a trusted, installed PHP checkout, set TENANCY_PHP_CHECKOUT to its absolute directory and run:

    go test -count=1 -run '^TestPHPWorkspaceRoundTrip$' -v .

PHP CLI needs PDO SQLite, ZIP and the installed Composer dependencies. This test skips when the variable is unset. Ordinary library use requires no PHP runtime.

The test establishes interchange for this database and manifest fixture. It does not certify application migration compatibility, a full PHP registry restore, PHP raw backups without a manifest, or arbitrary database extensions. Go preserves application data and adds its own identity table when absent. If a PHP application independently changes the key on a Go-origin workspace, its embedded identity must match the manifest for reimport.

## Capability matrix

| Area | PHP v1.1.0 | Go v1.0.0 |
| --- | --- | --- |
| Registry | Application records, path, lifecycle metadata and status | Caller-defined registry or optional SQLite registry, active and suspended records, UTC timestamps and counts |
| Storage | Named Laravel connection | Hashed filenames, context leases, read-only scopes and one coordinated writer per tenant |
| Migrations | Batch commands, seed and fresh options | Ordered batches of configured pending migrations and diagnostics for unknown migration names |
| Operations | Commands, inspection, doctor, events and stats | CLI, doctor, inspection, checkpoint, events, pool and registry counts, HTTP and queue middleware |
| Recovery | Raw and compressed backups, portable export, import, restore and reactivation | Raw Go snapshots, existing-target rollback copies, missing-file recovery, portable ZIP import and independent copies |
| Retention | Archive and purge | Archive, reactivate and age-checked purge with exact ID confirmation |

Cross-process writer arbitration, automatic schema translation and automatic Laravel queue registration remain outside the Go package.
