# Phase 1.5 patch notes

- Added migration `00011_resource_quotas_and_reservations.sql`.
- Added resource catalogue for compute instances/vCPU/memory, storage GiB and public IPs.
- Added organization/project quota limit tables with forced RLS.
- Added allocated/reserved usage ledger with forced RLS.
- Added atomic multi-resource reservation, idempotency, commit, release and expiry DB functions.
- Added bounded lazy expiry sweep to ensure stale reservations are freed on a subsequent reservation attempt.
- Added quota IAM permissions and owner/admin/billing-admin/project-role mappings.
- Added quota and usage APIs and the `internal/modules/quotas` application/repository interfaces.
- Added tests for no-configured-quota fail-closed behavior, multi-resource atomic reservations, idempotency including project scope, concurrent overbooking, expiry, tenant isolation and DB privilege boundaries.
- Added a dedicated Phase 1.5 apply/rollback path and updated CI to test migration 00011 rollback/reapply without rolling back Phase 1.4.8.

Usage counters are reservation-backed until the resource lifecycle services report actual provision/deprovision events. No default resource quotas are assigned.

- Separate `quotas.read` from `usage.read` at the row-policy and response-field layers; unauthorized usage values are omitted instead of being represented as zero.
- Allow quota managers to inspect counters required for safe limit changes.
- Treat organization-wide idempotency-key reuse by a different actor as a deterministic conflict.
- Add integration coverage for quota-only and usage-only project roles and cross-actor idempotency.

- Allow an organization quota manager to administer project overrides and recover reservations without separate project membership.
- Align reservation expiry and quota update locking order; restrict creator reservation visibility to active org/project membership.
- Extend integration coverage for organization-only quota managers and inherited organization cap visibility.
- Expire stale reservations on idempotent replay as well as on new idempotency keys.
- Avoid optimistic project `available` values when organization-wide usage is not visible; calculate capacity from both project and organization counters.

- Ensure unauthorized callers cannot infer idempotency-key existence: resource authorization is checked before replay lookup; integration tests distinguish unauthorized callers from authorized cross-actor conflicts.
- Assert that quota reads show no implicit numeric limit before an administrator configures an organization cap.
