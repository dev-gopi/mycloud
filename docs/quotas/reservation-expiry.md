# Quota reservation expiry worker

Reservation expiry adds a bounded background sweeper for reservations whose TTL has elapsed.
It reuses the Resource quotas per-organization transition function, so expiry remains
atomic with reserved-counter decrements and respects the existing quota ledger.

## Runtime

Run the dedicated worker as a separate supervised process:

```bash
make run-quota-expiry-worker
```

The worker loads only `QUOTA_WORKER_DATABASE_URL`; it does not require OIDC
configuration or invitation-encryption material. The URL authenticates as the
separate `mycloud_quota_worker` login. The existing `mycloud_worker` login
remains dedicated to outbox and invitation processing.

Defaults are a 15-second polling interval and a batch size of 250. The interval
is bounded from 1 second to 1 hour; the batch size is bounded from 1 to 1,000.
The worker performs one sweep immediately at startup, then one sweep per poll.
A full batch is picked up on the next poll. SIGINT and SIGTERM trigger graceful
shutdown.

## Database security

Migration `00012` adds a partial index and the no-tenant-argument function
`quotas.expire_due_reservations_worker(integer)`. It is `SECURITY DEFINER`,
owned by `mycloud_owner`, pins `search_path` to `pg_catalog`, and verifies the
login identity using `session_user`. Only `mycloud_quota_worker` receives
`EXECUTE` on this wrapper. The role receives schema `USAGE` but no direct table
privileges and cannot execute the per-organization helper.

Each invocation locks at most the configured number of due reservation rows
using `FOR UPDATE SKIP LOCKED`. This permits multiple worker replicas to share
the queue without double-releasing reservations.

## Verification

The platform apply script runs unit tests, race tests, vet, database integration
and RLS tests, the worker privilege/concurrency integration test, and builds the
worker runtime image:

```bash
./scripts/apply-platform.sh
```

To run only the worker-specific PostgreSQL integration test:

```bash
make test-quota-expiry-worker
```

Rollback removes migration `00012` only. Stop all quota-expiry worker processes
before rollback; Resource quotas migration `00011` and Docker volumes are retained.
