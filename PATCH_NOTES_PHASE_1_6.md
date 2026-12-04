# Phase 1.6 patch notes

- Added migration `00012_quota_expiry_worker.sql`.
- Added a global, batch-bounded reservation expiry function callable only by a dedicated `mycloud_quota_worker` database login.
- Kept the existing `mycloud_worker` login scoped to outbox/invitation processing; quota expiry uses its own generated password and `QUOTA_WORKER_DATABASE_URL`.
- Preserved the existing per-organization expiry helper and its `FOR UPDATE SKIP LOCKED` behavior.
- Added a partial index and a candidate-row query bounded by the requested batch size; concurrent workers use `SKIP LOCKED`.
- Added a Go expiry worker with an immediate startup sweep, configurable polling, bounded batches, structured logs, and graceful shutdown.
- Added `cmd/quota-expiry-worker` and a dedicated unprivileged Docker runtime target.
- Added a configuration loader that does not require OIDC or invitation-encryption settings.
- Added integration coverage for global batch processing, exactly-once counter release, and database role isolation.
- Added apply/rollback scripts and CI migration rollback/reapply coverage.

The worker does not provision infrastructure or measure live resource consumption.
