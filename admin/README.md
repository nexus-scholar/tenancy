# Tenant administration

`admin.Run(ctx, manager, registry, args, stdout, stderr)` embeds the dispatcher in an application. Provide the same registry used by the manager and configure application migrations in `tenancy.Config` before using `migrate` or `batch`. The caller owns authorization and the manager and registry lifetimes. Diagnostic output is JSON; command failures return an error.

The standalone `tenantctl` uses `-root DIRECTORY` and `-registry FILE`, or `TENANT_ROOT` and `TENANT_REGISTRY`. Both paths must be supplied explicitly. Global options precede the command. Run `tenantctl -help` for commands. The standalone binary cannot know application migrations and rejects `migrate` and `batch`; embed `admin.Run` for these commands.

Examples:

```text
tenantctl -root ./tenants -registry ./registry.sqlite register team-1
tenantctl -root ./tenants -registry ./registry.sqlite provision team-1
tenantctl -root ./tenants -registry ./registry.sqlite snapshot team-1 ./team-1.sqlite
tenantctl -root ./tenants -registry ./registry.sqlite restore -confirm team-1 team-1 ./team-1.sqlite
tenantctl -root ./tenants -registry ./registry.sqlite purge -confirm team-1 -min-age 720h team-1
```

Restore and purge require a confirmation matching the ID exactly. Purge additionally requires a positive retention duration; the manager enforces the lifecycle and age checks. Do not run separate managers against the same tenant directory concurrently. Commands that alter tenant data must be run by an authorized operator.
