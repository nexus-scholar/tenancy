# Implementation scope

The v1.0.0 package targets a single application process with trusted, private local directories. Use one manager for a given tenant root. Keep the central registry independent from tenant handles.

- manager.go and registry.go define admission and optional persistent lifecycle records.
- pool.go and scope.go own tenant leases, writer admission, read-only access and transaction nesting.
- storage.go owns explicit creation and pending Laravel migrations. diagnostics.go reports database and pool state.
- recovery.go handles verified raw snapshots and replacing restore. import.go publishes missing databases without overwrite. export.go handles the versioned archive.
- retention.go protects archives. operations.go handles connection settings, batch migrations, doctor and checkpoints. admin and cmd/tenantctl expose operator commands through the same manager APIs.
- middleware.go supplies HTTP and job entry points. The application authorizes users and controls job routing.

See README.md for operational limits and PHP_COMPARISON.md for the exact interchange boundary.
