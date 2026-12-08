# Asynchronous resource provisioning

## Request lifecycle

1. The API reserves quota and registers the resource as `pending`.
2. In the same PostgreSQL transaction, it calls `platform.enqueue_provisioning_job`; the resource and durable job either commit together or neither commits.
3. A worker leases due jobs through `platform.claim_provisioning_jobs`. Claim uses `FOR UPDATE SKIP LOCKED`; expired leases can be reclaimed.
4. The provider adapter performs the external operation using the job UUID as its idempotency token. This is at-least-once delivery, not exactly-once execution.
5. The worker finalizes through `platform.finish_provisioning_job`. Provision success activates the resource; delete success marks it deleted and releases the quota reservation. Retryable failures use bounded exponential backoff; permanent or exhausted failures become dead letters.

## Provider contract

Implement `provisioning.Provider` and register it under the exact `provider` value stored on the resource. `Provision` must be idempotent for a repeated job ID and return the stable external resource ID. `Delete` must be idempotent, treat an already-absent external resource as success, and treat an empty external resource ID as a no-op (for a resource deleted before provisioning completed). The adapter must honor context cancellation and classify permanent errors with `provisioning.PermanentError`.

The included `MockProvider` is for development and tests only. It is opt-in with `PROVISIONING_ENABLE_MOCK=true`, and the worker refuses to start with that flag outside `APP_ENV=development`. The worker also refuses to start when no provider adapter is registered. No cloud or hypervisor provider is enabled by default. An unregistered provider is dead-lettered rather than retried indefinitely.

## Run

```bash
# Apply migration 00015 and run the full platform checks
./scripts/apply-platform.sh

# Development-only example: allow the mock adapter for resources with provider="mock".
# Set these in .env before starting the worker.
APP_ENV=development
PROVISIONING_ENABLE_MOCK=true

# Build and run the worker explicitly (the Compose service is profile-gated)
docker compose --profile workers up -d --build provisioning-worker

# Or run it from the host
make run-provisioning-worker

# Inspect queue state as a database administrator
docker compose exec postgres psql -U postgres -d mycloud -c \"SELECT status,operation,count(*) FROM inventory.provisioning_jobs GROUP BY status,operation ORDER BY operation,status;\"
```

## Security boundary

`mycloud_worker` has no `inventory` schema usage and no direct table access. It can only execute two fixed-search-path `SECURITY DEFINER` functions in `platform`. The API can enqueue through one similarly restricted function and can read jobs under the same project-scoped inventory RLS predicate.

## Operational notes

- Multiple workers are safe; claims are serialized by row locks and leases. Jobs in a claimed batch are processed concurrently so later jobs do not sit idle while their leases age.
- Provider side effects can occur more than once after a worker crash or lease expiry. Provider idempotency is mandatory; adapters should use bounded operation timeouts and tolerate duplicate calls.
- A provision job that permanently fails marks the resource `failed`; its uncommitted quota reservation is compensated by the existing reservation-expiry worker.
- If provisioning succeeds after its quota reservation has expired or been released, the finalizer queues compensating deletion rather than publishing an unmetered active resource.
- A delete job only releases committed quota after the provider confirms deletion. Failed deletes remain visible as `failed` and retain allocated quota until deletion is retried successfully.
- Monitor `queued`, `retrying`, `running`, and `dead_letter` counts, oldest queued age, attempt counts, and lease expirations.


## Libvirt integration

The `libvirt` provider is implemented by a separate mTLS host agent on a Linux KVM/QEMU host. The worker must be configured with `LIBVIRT_AGENT_ENABLED=true`, the client certificate and CA, and an exact `LIBVIRT_REGION`. The host agent validates the compute metadata contract and only creates/deletes a constrained VM definition. See [the libvirt host-agent guide](libvirt-host-agent.md) before enabling this adapter.


Customer-facing operation status, immutable attempt history and safe cleanup retry are documented in [Resource operation history](operation-history.md).
