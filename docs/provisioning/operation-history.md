# Resource operation history

MyCloud exposes durable provisioning and cleanup operations to project members who have `inventory.resources.read`. Operation retries require `inventory.resources.manage`.

## Customer API

- `GET /api/v1/organizations/{organizationID}/projects/{projectID}/operations` lists operations. Optional filters are `status`, `page_size` (1–100) and `page_token` (UUID from the prior page).
- `GET .../operations/{operationID}` returns the current job state, resource state, attempt counters, latest error and `can_retry` flag.
- `GET .../operations/{operationID}/attempts` returns immutable queue and worker events, newest first.
- `POST .../operations/{operationID}/retry` requeues a safe cleanup operation.

The retry endpoint is intentionally limited to a delete operation in `dead_letter` whose resource is still `failed`. It uses the existing resource lifecycle transition, which locks the resource and requeues the existing delete job atomically. Manual provisioning retries are not offered: they need a fresh quota reservation and a provider-specific recovery decision. Users should resolve the issue and submit a new launch request rather than bypass quota reservation rules.

## Event history

Migration `00020_provisioning_operation_history.sql` adds `inventory.provisioning_job_events`. An `AFTER INSERT OR UPDATE` trigger records job creation, attempt starts, retry schedules, successful completion, dead-letter transitions and manual cleanup retry requests. A `baseline_snapshot` is written for each job that existed when the migration was applied; historical attempts before the migration cannot be reconstructed.

The event table is forced through RLS. Application access is read-only and scoped through `app_private.can_read_inventory_resource(organization_id, project_id)`. Worker roles do not receive direct access to the jobs or event tables. The existing worker continues to claim and finalize jobs through its restricted `SECURITY DEFINER` functions.

## Console

The Operations page is project-scoped. It lists resource name/type, operation, queue status, attempt count, last error and update time. Details show the operation state and newest-first event history. A Retry cleanup action is rendered only when the API reports `can_retry=true`; the API remains authoritative and rechecks eligibility when the action is submitted.

## Verification

Run `./scripts/project-check.sh`. When PostgreSQL integration credentials are configured, the inventory integration test verifies that new operations appear in the operation list, have an initial queued event, cannot be read across projects, and cannot have their history deleted by `mycloud_app`.
