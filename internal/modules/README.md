# Domain module ownership and implementation status

| Domain | Current source of truth | Status / boundary |
|---|---|---|
| Identity | `identity/`, `platform/authn/`, Keycloak | OIDC verification and user synchronization implemented; IdP owns passwords and MFA. |
| Organizations and projects | `tenancy/` | Implemented in the tenancy aggregate; separate packages are not required yet. |
| IAM | `iam/` | Role/permission checks and database-backed authorization implemented. |
| Compute | `compute/` | Host enrollment, heartbeat, capacity and placement implemented. |
| Provisioning | `provisioning/`, `hostagent/` | Durable jobs, retries, mTLS provider and libvirt operations implemented. |
| Inventory | `inventory/` | Project-scoped resource records and lifecycle events implemented. |
| Quotas | `quotas/` | Reservation-backed limits and expiry implemented. |
| Metering | `metering/` | Immutable usage ingestion, hourly aggregation and reconciliation implemented. |
| Notifications | `notifications/outbox/` | Transactional invitation outbox and SMTP delivery implemented. |
| Audit | `audit/` | Query API normalizes the append-only IAM and inventory lifecycle streams with tenant-scoped filtering and keyset pagination. Other domains are not yet projected. |
| Images, network, storage, regions | corresponding directories | Not implemented as domain modules; see their local READMEs. |
| Scheduler | `compute/` plus provisioning worker | Placement is integrated; no separate scheduler process. |

Create new modules only when they have owned data/contracts, application services, repository boundaries, API authorization, migrations/RLS where needed, and tests. Avoid empty `main.go` or no-op interface stubs that make a feature look implemented.
