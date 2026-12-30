# Changelog

## v1.0.0

First public release of `github.com/nexus-scholar/tenancy`. Earlier versions were local development builds.

- Support existing application-owned workspace databases with catalog resolution and identity checks.
- Bound how many additional leases a tenant can take while another tenant waits for capacity.
- Verify recovery after abrupt process termination with an unfinished transaction.

- Add archive, reactivation, retention checks and confirmed purge. Keep registry suspension independent.
- Add doctor, batch migrations, checkpoints, SQLite settings, maintenance events and tenantctl.
- Add Laravel queue middleware, an offline Laravel AI example and bilingual documentation.
- Existing live files and the tenant-sqlite/v1 export format remain compatible. Use keyed Config literals for the added optional fields.

## v0.2.0

- Add optional persistent SQLRegistry registration, suspension, resume, lookup and status counts. Custom registries continue to work.
- Add Inspect for idle tenant health, table and migration diagnostics, and Stats for manager occupancy.
- Add RecoverMissing for absent registered databases, with no-overwrite publication.
- Add Export, VerifyExport, Import and ImportAs for versioned ZIP transfers including PHP tenant-sqlite/v1 workspaces.
- Upgrading callers must pass fresh contexts to HTTP and job adapters. Use explicit nested Read or Write inside an existing scope.

- Add offline VerifySnapshot for standalone Go SQLite snapshots.
- Refuse self-restore, orphaned provisioning sidecars, nil registry pointers and nil HTTP resolvers. Hold snapshot leases through verification and publication.
- Reject migration re-entry and scoped HTTP/job dispatch. Pass fresh contexts to these adapters.
- Release failed opener reservations and close SQLite handles outside the pool mutex.

## v0.1.0

Initial local release for Laravel Go v0.7.0. Includes registry-backed provisioning and migration, bounded tenant leases, separate SQLite reader and writer handles, managed transactions, HTTP and job adapters, live snapshots, and offline restore with retained rollback files.

This release is intended for single-process applications with a trusted local database directory. Its API may change before v1.0.0.
