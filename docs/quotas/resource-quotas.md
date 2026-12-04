# Resource quotas and reservations

## Scope

Resource quotas adds a tenant-scoped quota catalogue, organization and project limits, reservation-backed usage counters, and atomic multi-resource reservations. It does not provision VMs, volumes, networks or public IPs. Those services call the internal `quotas.ReservationManager` as their resource lifecycle is implemented.

## Resource catalogue

| Resource key | Unit | Permission required to reserve |
|---|---:|---|
| `compute.instances` | instance | `compute.instances.create` |
| `compute.vcpu` | vCPU | `compute.instances.create` |
| `compute.memory_mib` | MiB | `compute.instances.create` |
| `storage.volume_gib` | GiB | `storage.volumes.create` |
| `network.public_ips` | IP | `network.networks.create` |

The catalogue is seeded by migration `00011`. It is read-only to the runtime API. New resource types require a reviewed migration that adds the catalogue entry and its resource permission.

## Limit behavior

- Limits may be set at organization or project scope.
- A project limit cannot exceed the corresponding organization limit. If no project override exists, the organization limit is effective.
- A limit cannot be lowered below the sum of allocated and reserved usage for that scope.
- No default numeric quotas are assigned. Reservation is denied with `quota_not_configured` until an organization limit exists for every requested resource. This is deliberately fail-closed.
- Zero is a valid limit and prohibits reservation of that resource.

## Reservation lifecycle

`ReserveResources` accepts 1–20 unique resource keys, a stable idempotency key, and a TTL from 1 second to 24 hours. Requests are normalized and sorted by resource key. PostgreSQL takes an organization/idempotency advisory transaction lock, locks organization/project limit rows in deterministic resource order before sweeping expired reservations, then locks usage counters in deterministic order. It checks every item and writes the reservation group, items and reserved counters in the same transaction. Limit changes and reservations use the same limit-before-usage lock order to reduce deadlock risk. A failed item rolls back the complete multi-resource request.

The same idempotency key is unique within an organization and can be replayed only for the same actor, project and normalized resource payload. Resource-specific project permissions are rechecked before an idempotent replay, so a permission revocation does not leave an old reservation retrievable. An otherwise-authorized different actor, a different project, or a different payload receives an idempotency conflict; a caller without the required resource permission receives `403` before the database reveals whether that key exists.

Commit moves quantity from `reserved` to `allocated`; a reservation creator's resource-specific project permission is rechecked at commit time, while an organization quota manager may perform administrative recovery. Release reverses reserved or allocated usage exactly once. The reservation creator can read/transition their own reservation while still an active identity, organization member, and project member. A project `usage.read` grant can inspect reservation group/item details; `quotas.read` alone cannot. An organization quota manager can inspect, commit, or release reservations in that organization without project membership for administrative recovery. Expiry moves pending reservations to `expired` and decrements reserved counters. Expired reservations are swept in bounded batches both by the explicit expiry operation and lazily when a new reservation is attempted for that organization, including a replay of an expired idempotency key. A later scheduler/worker implementation should call `ExpireReservations` periodically so quiet organizations do not retain stale display counters.

## Security model

- `mycloud_app` has SELECT access to the catalogue and tenant-policy-controlled DML on quota limits only. It cannot directly mutate usage/reservation ledgers.
- `quotas.read` and `usage.read` are independent. A quota-only caller receives limits but usage fields are omitted; a usage-only caller receives counters but does not see quota limits. For a project view, the `available` value is omitted unless the caller can also read organization usage, because other projects consume the same organization cap and a project-only counter would overstate true availability. Organization quota managers can inspect usage because limit reductions must be checked against allocated and reserved amounts.
- Reservation lifecycle mutations run through `SECURITY DEFINER` database functions owned by `mycloud_owner`, with fixed `search_path = pg_catalog`; PUBLIC execution is revoked.
- The internal expiry sweep is not executable by the API role. It can only be invoked from the reviewed reserve/expire functions.
- `mycloud_app` cannot directly execute `app_private.has_project_permission`; project authorization is mediated by the narrow `can_read_project_quotas` wrapper.
- Forced RLS applies to quota limits, usage, reservation groups and reservation items. Reservation creator visibility is membership-aware, so a suspended/removed project member does not retain access merely because their user ID remains on a historical reservation row.
- API endpoints are IAM-gated and transaction-local user/organization context is set by `dbscope`.

## API

| Method | Path | IAM permission |
|---|---|---|
| GET | `/api/v1/organizations/{organizationID}/quotas` | `quotas.read` |
| GET | `/api/v1/organizations/{organizationID}/usage` | `usage.read` or `quotas.manage` |
| PUT | `/api/v1/organizations/{organizationID}/quotas/{resourceKey}` | `quotas.manage` |
| PUT | `/api/v1/organizations/{organizationID}/projects/{projectID}/quotas/{resourceKey}` | `quotas.manage` |
| GET | `/api/v1/organizations/{organizationID}/projects/{projectID}/quotas` | project `quotas.read` or organization `quotas.manage` |
| GET | `/api/v1/organizations/{organizationID}/projects/{projectID}/usage` | project `usage.read` or organization `quotas.manage` |

Reservation operations are intentionally exposed as an internal Go application interface, not as public HTTP endpoints, until the compute/storage/network provisioning services are ready to orchestrate them.

## Verification

Run `make test`, `make vet`, `go test -race ./...`, `make test-integration`, `make test-rls`, and `make migrate-status`. `make test-rls` includes cross-tenant quota visibility, reservation concurrency, idempotency and ledger privilege assertions.

Reservation group/item details are usage data, not quota metadata. Project `quotas.read` permission alone does not expose reservation records; callers need project `usage.read`, be the active reservation creator, or hold organization `quotas.manage`.

Quota metadata is deliberately column-scoped: the API cannot delete quota rows or rewrite the scope/resource/creator identity of an existing limit. Inserts and updates must attribute the current authenticated user.


## Inventory integration (Phase 1.8)

Resource registration reserves quota before creating a project inventory record. Moving a resource to `active` commits the reservation into allocated usage. A failed provisioning attempt releases the reservation; reaching `deleted` releases either reserved or committed usage. A failed update does not release the allocation of an already-active resource. The inventory module retries idempotent reservation transitions after recoverable failures; quota admission remains owned by this module.
