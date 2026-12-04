# Phase 1.7 — Resource usage metering and accounting foundation

## Delivered scope

1. New `metering` module with exact-decimal event ingestion, idempotent source-event handling, hourly counter queries and quota reconciliation.
2. Migration `00013_resource_usage_metering.sql` with metric catalogue, append-only events, hourly/current projections, RLS, trigger-owned projections and project `usage.ingest` permission.
3. Authenticated API endpoints for project event ingestion, hourly counter reporting and project quota reconciliation.
4. Integration coverage for event deduplication, conflict behavior, aggregates, out-of-order gauges, project scoping and event immutability.
5. Metering documentation and OpenAPI definitions.

## Accounting invariant

Metering observations never directly mutate `quotas.usage.allocated` or `quotas.usage.reserved`. The reconciliation API reports drift; it does not repair it. Reservation-backed quota accounting remains the admission-control source of truth.

## Verification

Run:

```bash
./scripts/apply-platform.sh
make test-metering-integration
make test-rls
make race
make vet
```

The database-backed test requires an initialized `.env`, migration version 13, and `MYCLOUD_TEST_DATABASE_URL` plus `MYCLOUD_TEST_CLEANUP_DATABASE_URL` as supplied by the Makefile target.

## Deferred work

Authenticated host-agent ingestion, mTLS source identity, pricing/rating, invoices, lifecycle reconciliation that can update quota counters, event retention/partitioning, and multi-region streaming are not part of Phase 1.7.

## Rollback

`./scripts/rollback-usage-metering.sh` explicitly removes Phase 1.7 metering tables, functions, permissions and recorded usage data. Stop API writes first. It only runs when migration 00013 is the latest applied migration.
