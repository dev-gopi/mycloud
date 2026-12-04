# MyCloud Phase 1.6 — Quota reservation expiry worker

## Goal

Move reservation expiry from a lazy-only safeguard to a continuously running,
bounded background maintenance process. Quiet organizations must not retain
expired reservations in their displayed `reserved` counters indefinitely.

## Scope

- Add migration `00012` with a global, bounded expiry entry point.
- Reuse `quotas.expire_due_reservations` so existing row locking, `SKIP LOCKED`,
  reservation-state transitions, and counter decrements remain the single source
  of truth.
- Add a Go worker that runs an immediate sweep and polls at a configurable interval.
- Add a dedicated `cmd/quota-expiry-worker` entry point and unprivileged runtime image.
- Use a separate `mycloud_quota_worker` database login via `QUOTA_WORKER_DATABASE_URL`; the existing `mycloud_worker` remains limited to outbox/invitation processing.
- Grant the worker only schema usage and EXECUTE on the no-tenant-argument
  `quotas.expire_due_reservations_worker(integer)` function. It gets no direct
  quota-table privileges and cannot invoke the tenant-scoped helper.
- Add unit, PostgreSQL integration, batch-bound, and database privilege tests.

## Explicitly out of scope

- VM/compute provisioning or deprovisioning.
- Live metering of CPU, memory, disk, network, or public IP consumption.
- Billing, invoices, price plans, and payment collection.
- A general-purpose scheduler or task queue.
- Reservation recovery workflows beyond the expiry state transition already
  provided in Phase 1.5.

## Configuration

| Variable | Default | Bounds |
|---|---:|---:|
| `QUOTA_EXPIRY_POLL_INTERVAL` | `15s` | `1s` to `1h` |
| `QUOTA_EXPIRY_BATCH_SIZE` | `250` | `1` to `1000` |

The worker uses `QUOTA_WORKER_DATABASE_URL`, which connects as the separate
`mycloud_quota_worker` login. Phase 1.6 creates a new password and URL for an
existing Phase 1.5 `.env` file; it does not reuse the outbox worker credentials.
The quota worker does not validate OIDC settings or access the invitation-encryption key.

## Security contract

The worker never chooses or impersonates an organization user. Its SQL entry
point accepts only a bounded batch size and identifies the caller through
`session_user = 'mycloud_quota_worker'`. The function is `SECURITY DEFINER`, owned by
`mycloud_owner`, and has a fixed `search_path`. The runtime worker role receives
no SELECT/UPDATE/DELETE privileges on `quotas.*` tables and no EXECUTE on the
internal per-organization expiry helper. All state changes occur inside the
reviewed database function and are bounded by `p_batch_size`.

Multiple worker instances can run safely: the global entry point locks at
most one configured batch of oldest-due candidate rows with `FOR UPDATE SKIP
LOCKED`, then the existing tenant expiry function performs the state transition.
A reservation locked by another worker or reservation transition is not expired
twice, and each invocation scans/locks no more than its configured candidate
batch.

## Acceptance criteria

1. Migration `00012` applies as `mycloud_owner` and rolls back to migration `00011`.
2. The worker starts without OIDC or invitation-encryption settings.
3. Worker configuration rejects invalid intervals and batch sizes.
4. The worker performs a sweep immediately at startup and then polls until
   graceful context cancellation.
5. Each database call scans/locks no more than the configured number of due
   candidate reservations and expires no more than that batch size.
6. Expired reservations transition to `expired` and decrement both organization
   and project reserved counters exactly once.
7. The `mycloud_quota_worker` role can execute only the global expiry function and
   cannot directly read or mutate quota tables or execute the tenant helper.
8. Neither `mycloud_app` nor the existing `mycloud_worker` outbox role can execute
   the global worker function.
9. `go test ./...`, `go test -race ./...`, `go vet ./...`, the full PostgreSQL
   integration suite, RLS tests, and the quota expiry worker integration test pass.
10. The quota expiry worker runtime image builds successfully.

## Apply and rollback

```bash
chmod +x scripts/apply-phase-1.6.sh scripts/rollback-phase-1.6.sh scripts/ensure-quota-worker-env.sh
./scripts/apply-phase-1.6.sh
```

Rollback stops quota-expiry worker processes and then runs:

```bash
./scripts/rollback-phase-1.6.sh
```

The rollback removes only migration `00012`; it does not remove Docker volumes
or roll back Phase 1.5.
