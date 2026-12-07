# Resource usage metering and accounting

## Scope and accounting boundary

The metering module provides the resource measurement pipeline: an append-only usage event log, idempotent ingestion, trigger-maintained hourly counter aggregates, latest-value gauge projections, and project-level comparison with the quota allocation ledger.

Metering is deliberately separate from `quotas.usage`:

- `quotas.usage.allocated` and `quotas.usage.reserved` remain the admission-control ledger used to enforce configured quota limits.
- `metering.usage_events` records what a trusted project usage-ingest caller observed.
- `metering.usage_hourly` is a derived counter projection.
- `metering.current_usage` is a derived gauge projection, latest per stable `source_id`.
- Reconciliation reports differences. It does not rewrite quota counters, create reservations, or commit/release resources.

No price, currency, invoice, or billing calculation is performed by the metering module.

## Measurement contract

Each event is scoped to one organization and project and carries a metric key, stable source identifier, source event identifier, exact decimal quantity, observation interval and optional JSON object metadata (up to 8 KiB and 64 top-level properties).

Quantities are JSON decimal **strings**, not floating-point numbers. The database stores them as `NUMERIC(24,6)` and rejects negative values. Metric type determines interval semantics:

- `gauge`: a point-in-time observation. `period_start` must equal `period_end`; zero is valid. The latest sample per `(organization, project, metric, source)` becomes current usage. Older, out-of-order events remain in the immutable log but do not move the current projection backwards.
- `counter`: an additive amount accumulated over `[period_start, period_end)`. The interval must be positive and no longer than 24 hours; the quantity must be positive. `period_end` may not be more than five minutes in the future. The full event amount is assigned to the UTC hour containing `period_end`; it is not prorated across the interval. Send shorter source intervals when accurate per-hour attribution is required.

An event is idempotent within an organization for `(source_id, source_event_id)`. An exact retry returns the original event with `duplicate=true`. Reusing the same key for a different project or payload returns a generic conflict, without disclosing the existing event.

`source_id` must be stable for the logical partition that emits measurements. For gauge metrics, source partitions must not overlap when callers expect a sum across sources; otherwise reconciliation will overcount by design. A source must report a zero gauge when its allocation is removed, because old source readings are retained until an explicit zero sample or an owner-controlled retention operation. For counter metrics, interval events from one source must not represent overlapping usage, or totals will be double-counted. `source_event_id` must remain stable across retries.

## Initial metric catalogue

### Gauge metrics (quota-aligned)

| Metric key | Unit | Reconciles with |
|---|---|---|
| `compute.instances` | instance | `quotas.usage.allocated` |
| `compute.vcpu` | vCPU | `quotas.usage.allocated` |
| `compute.memory_mib` | MiB | `quotas.usage.allocated` |
| `storage.volume_gib` | GiB | `quotas.usage.allocated` |
| `network.public_ips` | IP | `quotas.usage.allocated` |

### Counter metrics

| Metric key | Unit | Meaning |
|---|---|---|
| `compute.instance_seconds` | instance-second | Instance runtime accumulated over an interval |
| `compute.vcpu_seconds` | vCPU-second | vCPU runtime accumulated over an interval |
| `compute.memory_mib_seconds` | MiB-second | Memory runtime accumulated over an interval |
| `storage.gibibyte_seconds` | GiB-second | Provisioned block-capacity time accumulated over an interval |
| `network.egress_bytes` | byte | Egress bytes transferred over an interval |

The catalogue is read-only to the runtime API. Adding or changing a metric requires a reviewed database migration.

## API and authorization

The metering endpoints require an OIDC bearer token and project IAM authorization:

- `POST /api/v1/organizations/{organizationID}/projects/{projectID}/usage-events` — requires project `usage.ingest` (granted to project administrators only).
- `GET /api/v1/organizations/{organizationID}/projects/{projectID}/metering/hourly?metric_key=...&from=...&to=...` — requires project `usage.read`.
- `GET /api/v1/organizations/{organizationID}/projects/{projectID}/usage/reconciliation` — requires project `usage.read`.

Hourly query boundaries must be UTC hour boundaries, `to` must be after `from`, and a query may span at most 31 days. Gaps are omitted rather than filled with synthetic zero buckets.

Example counter event:

```json
{
  "metric_key": "network.egress_bytes",
  "source_id": "host-agent-west-01",
  "source_event_id": "interface-eth0-20261204T110000Z",
  "quantity": "1024.250000",
  "period_start": "2026-12-04T10:59:00Z",
  "period_end": "2026-12-04T11:00:00Z",
  "metadata": { "interface": "eth0", "region": "west" }
}
```

Example current gauge event:

```json
{
  "metric_key": "compute.vcpu",
  "source_id": "compute-host-west-01",
  "source_event_id": "host-snapshot-00000421",
  "quantity": "12.000000",
  "period_start": "2026-12-04T11:00:00Z",
  "period_end": "2026-12-04T11:00:00Z"
}
```

## Data integrity and security

- The API can INSERT and SELECT usage events but cannot UPDATE, DELETE or TRUNCATE them.
- A trigger rejects event mutation; only tenant/project cascades under the non-login database owner may remove rows.
- An `AFTER INSERT` `SECURITY DEFINER` trigger writes the hourly/current projections. The trigger owner is `mycloud_owner`, its `search_path` is fixed to `pg_catalog`, and object names are schema-qualified.
- Runtime roles cannot write projection tables directly.
- Usage events, hourly projections and current projections use forced PostgreSQL RLS. Queries are transaction-scoped through `dbscope`.
- A project `usage.ingest` permission is required for insertion. Existing `usage.read` controls reports.
- The API ingestion route is intended for trusted control-plane integrations and project administrators. `source_id` is an idempotency/partition identifier, not an authentication credential. Host-agent identity enrollment, mTLS and direct host-agent ingestion are handled separately by the compute and host-agent modules.
- Ingestion is allowed only while the project is active. The database RLS predicate independently checks the project status and project `usage.ingest` permission.

## Reconciliation

Project reconciliation compares the sum of latest gauge observations across sources to the project's `quotas.usage.allocated` value for the matching quota resource:

- `matched`: an observation exists and equals allocated usage.
- `drift`: an observation exists and differs from allocated usage; `difference = observed - allocated`.
- `unobserved`: no gauge source has reported yet; the API does not assume that an absent sample means zero.

The response includes `latest_observed_at`, the newest sample timestamp across the gauge sources. `matched` means the latest known readings equal the quota ledger; it does not guarantee those readings are fresh. Producers should report zero-valued gauge samples when an allocation is removed. The module does not silently expire old sources or infer that a missing agent means zero.

Reconciliation is diagnostic only. The quota ledger remains authoritative for admission until a separately reviewed resource lifecycle reconciler is implemented.

## Operational commands

```bash
make test
make test-integration
make test-metering-integration
make test-rls
make race
make vet
```

Migration: `00013_resource_usage_metering.sql`.

## Explicit non-goals

- Pricing, invoices, currencies, customer billing or tax.
- Host-agent authentication/enrollment, mTLS or remote host telemetry delivery.
- Automatic quota counter repair or resource lifecycle mutation.
- Long-term event retention/partition rotation or a separate warehouse/OLAP system.
- Multi-region aggregation and high-availability streaming ingestion.
