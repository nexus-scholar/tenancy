# Laravel Go Tenant SQLite implementation scope

Local v0.1.0 targets for single-process applications on local disk. Use native Laravel Go with one managed writer per tenant and read-only access by default. Independently opened connections remain outside this coordination.

1. Build the registry contract, explicit provisioning, existing-only access and tenant migrations.
2. Implement bounded leases, idle eviction and graceful shutdown. Count reader and writer connections together.
3. Expose Read, Write and Transaction. Preserve matching nested transactions, reject tenant switches and release resources on failure.
4. Integrate HTTP and queue scopes. Add verified live snapshots and offline restore.
5. Port the relevant regression tests from the archived harness, add CI and ship a working example with documentation. Add tests alongside each feature.

Defer multi-process coordination, PHP export interchange and automatic retries. Keep pool sizes configurable.
