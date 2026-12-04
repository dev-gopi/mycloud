# Install Phase 1.7

The Phase 1.7 implementation is additive to Phase 1.6 and uses migration `00013_resource_usage_metering.sql`.

From the repository root:

```bash
./scripts/apply-platform.sh
```

The platform script starts local dependencies, bootstraps existing database roles, applies all outstanding migrations and runs the Go/integration/RLS checks. It does not delete named volumes.

For a focused metering integration test:

```bash
make test-metering-integration
```

For the complete test suite:

```bash
make test
make test-integration
make test-rls
make race
make vet
```

The API routes are enabled by the normal API startup. `POST .../usage-events` requires project `usage.ingest` (project administrator); hourly reporting and reconciliation require `usage.read`.

Do not edit event rows directly. Metering events are append-only; derived hourly and current projections are written only by the migration-owned trigger function.

## Rollback

Migration 00013 rollback deletes all Phase 1.7 metering data. Stop API writes and run the explicit confirmation script only when a full metering rollback is intended:

```bash
./scripts/rollback-usage-metering.sh
```

The script refuses to run unless migration 00013 is the latest applied migration.
