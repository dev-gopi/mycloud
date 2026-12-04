# Resource inventory and lifecycle (Phase 1.8)

## Responsibilities

`inventory.resources` is the control-plane registry for provisioned or requested resources. It is project-scoped and stores the resource kind, quota resource key, provider, region, quantity, provider identifier, state, and metadata. `inventory.lifecycle_events` is the append-only history of registration and state changes.

The resource-type catalogue maps supported resource kinds (`compute.instance`, `compute.vcpu`, `compute.memory`, `storage.volume`, and `network.public_ip`) to their quota resource keys. A type/key mismatch is rejected by both application validation and a composite database foreign key.

Quota reservations use a 15-minute initial TTL. If the reservation expiry worker wins before provisioning starts, the resource remains in its current non-active state; the provisioning consumer should transition it to `failed` or the operator should reconcile it. Phase 1.8 does not add a separate stale-resource cleanup worker.

The inventory does not perform cloud provisioning itself. It provides the durable state machine and API boundary that a provider adapter, scheduler, or host agent can consume in a later phase.

## Lifecycle

```text
pending -> provisioning -> active -> updating -> active
    |           |             |          |
    +-> failed  +-> failed    +-> deleting
    +-> deleting              updating -> failed
failed -> deleting -> deleted
```

`deleted` is terminal. A failed provisioning attempt releases its quota reservation. A failed update preserves the existing committed allocation. Deletion releases the committed allocation only after the resource reaches `deleted`.

## Quota saga

Resource creation first calls the existing quota reservation manager using the request idempotency key, resource key, and quantity. The inventory row is then inserted in `pending` state with the reservation ID. If insertion fails, the service compensates by releasing the reservation. A conflicting reuse of the key is not compensated because it may refer to an existing resource.

Before a resource is published as `active`, the service commits the reservation. After a resource reaches `deleted`, the service releases the reservation, which decrements the committed allocation. These operations are idempotent and should be retried if the process fails between the quota operation and inventory state transition. Quota admission remains authoritative in the existing `quotas` module.

## API

- `POST /api/v1/organizations/{organizationID}/projects/{projectID}/resources`
- `GET /api/v1/organizations/{organizationID}/projects/{projectID}/resources`
- `GET /api/v1/organizations/{organizationID}/projects/{projectID}/resources/{resourceID}`
- `POST /api/v1/organizations/{organizationID}/projects/{projectID}/resources/{resourceID}/transitions`
- `GET /api/v1/organizations/{organizationID}/projects/{projectID}/resources/{resourceID}/events`

Permissions are `inventory.resources.create`, `inventory.resources.read`, and `inventory.resources.manage`. Database RLS independently scopes all records to the authenticated organization and active project.

## Operational notes

- Registering a resource does not invoke a provider. A future provisioning worker will claim `pending` resources and move them to `provisioning`.
- The lifecycle transition database function locks the resource row and validates the transition graph.
- The API cannot directly update resource status or mutate lifecycle events.
- Resource listing is capped at the most recent 200 records; lifecycle history is capped at 500 events per request.
- Metering events remain separate immutable measurements. This phase does not derive billing charges or modify metering data.
