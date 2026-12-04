# Phase 1.7 patch notes

- Added `internal/modules/metering` for exact-decimal immutable usage ingestion, idempotency, hourly aggregation reads and quota reconciliation.
- Added migration `00013_resource_usage_metering.sql` with metric catalogue, tenant RLS, append-only event rows, derived projections and `usage.ingest` project permission.
- Added authenticated project metering handlers and wired them into API startup.
- Added OpenAPI definitions, unit/API tests, database integration test, Makefile target and docs.
- Preserved the meaning of existing quota counters: reconciliation is read-only and never auto-adjusts `quotas.usage`.
- Host-agent authentication/mTLS, billing/pricing and automatic resource lifecycle repair remain deferred.
