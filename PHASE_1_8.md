# Phase 1.8 — Resource Inventory and Lifecycle

## Delivered

- Project-scoped resource registry in the `inventory` schema, with a controlled resource-type to quota-key catalogue (`compute.instance`, `compute.vcpu`, `compute.memory`, `storage.volume`, `network.public_ip`).
- Quota reservation before resource registration, with compensation on failed registration.
- Idempotent resource registration by organization, project, and caller-supplied key.
- Validated, row-locked lifecycle transitions and append-only lifecycle history.
- Quota commit before `active`; quota release after failed provisioning or completed deletion.
- Project IAM permissions and forced RLS policies.
- REST endpoints, OpenAPI contract, and lifecycle documentation.

## Lifecycle states

`pending`, `provisioning`, `active`, `updating`, `deleting`, `deleted`, `failed`.
`deleted` is terminal. A failed provisioning request must be registered again with a new idempotency key; a failed update retains its committed allocation.

## Verification

Run `./scripts/apply-phase-1.8.sh`. It applies migration 00014, refreshes least-privilege ownership/grants, runs unit/static/race/integration checks, and checks migration status.

Provider-specific provisioning is intentionally not part of this phase. No VM, volume, network, or cloud resource is created by this API yet.
