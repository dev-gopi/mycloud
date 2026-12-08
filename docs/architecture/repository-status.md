# Repository implementation status and package boundaries

**Audit baseline:** uploaded MyCloud source archive inspected on 2026-12-08. This is a source-level review, not a formal security certification or a claim that every runtime path has been exercised on every deployment target.

Use the statuses below literally:

- **Implemented:** a working package, API/runtime path, persistence and relevant tests exist in this repository.
- **Partial:** some related behavior exists, but the named capability is not a complete product/service boundary.
- **Planned:** the directory is an intentional extension point; no production feature should be advertised from it yet.
- **Operational scaffold:** documentation, examples or local deployment support exist, but a production deployment solution does not.

## Implemented control-plane capabilities

| Capability | Current owner | Evidence / boundary |
|---|---|---|
| OIDC identity synchronization | `internal/modules/identity`, `internal/platform/authn`, Keycloak | OIDC JWT verification and user synchronization; Keycloak owns passwords, MFA and credential recovery. |
| Organizations, projects, invitations and organization/project membership | `internal/modules/tenancy` | These aggregates intentionally live in `tenancy`; empty `organizations` and `projects` folders are not missing duplicate implementations. Project member list/add/role/status/removal APIs now build on existing memberships and scoped IAM bindings. The embedded console exposes project-specific team controls and protects the project creator from role/removal actions. |
| IAM | `internal/modules/iam` | Scope-aware role/permission evaluation and database-backed bindings. |
| PostgreSQL access control | `migrations/`, `internal/platform/dbscope`, `scripts/` | Dedicated non-superuser runtime roles, tenant/project RLS and narrow security-definer functions. RLS is not a substitute for parameterized SQL or application authorization. |
| Quotas and reservation accounting | `internal/modules/quotas` | Organization/project quota catalog, reservations, commit/release transitions and expiry worker. A newly created organization does not receive an unlimited default quota. |
| Usage metering | `internal/modules/metering` | Immutable idempotent event ingestion, hourly counter aggregation, gauge projection and reconciliation. Reconciliation reports drift; it does not rewrite quota ledger counters. |
| Resource inventory and lifecycle | `internal/modules/inventory` | Project-scoped inventory and append-only lifecycle events. This is not a general audit-history service. |
| Durable asynchronous provisioning | `internal/modules/provisioning`, `migrations/00015...` | Jobs are persisted and leased directly in PostgreSQL. Provider operations must be idempotent. This is not a RabbitMQ-backed provisioning queue. |
| Libvirt execution | `internal/hostagent`, `internal/modules/provisioning` | Fixed `virsh`/`qemu-img` operations behind an mTLS host-agent API; real VM create/delete was exercised by the development integration test reported by the maintainer. |
| Host enrollment and placement | `internal/modules/compute`, `migrations/00016...` | One-time enrollment token digest, HTTPS heartbeat, capacity snapshots, host reservation and exact-region deterministic placement. The first release is organization-dedicated and single-region in practice. |
| Invitation email | `internal/modules/notifications/outbox`, `cmd/worker/outbox` | Transactional PostgreSQL outbox polled by the SMTP worker; encrypted invitation secret material. |
| Browser console | `internal/app/console` | Vanilla HTML/CSS/JavaScript embedded into the Go API. `web/` is not the active frontend source tree. |
| Machine image catalogue and operator distribution | `internal/modules/images`, `cmd/image-import`, `cmd/image-distribute`, `internal/hostagent` | Organization-owned immutable QCOW2 versions, content-addressed storage, import validation, publication checks, and explicit operator-driven mTLS transfer to a selected host. Automatic distribution scheduling, host cache reconciliation, publisher signatures and malware scanning are not included. |

## Partial capabilities and missing product APIs

| Area | What exists | What remains |
|---|---|---|
| Unified audit | Tenant-scoped query API and console over append-only IAM and inventory lifecycle streams | Other-domain event sources, correlation/request IDs, export, retention and archive policy remain future work. Existing streams remain owned by their source modules. |
| Project IAM | Backend API and console for listing, adding, role changes, suspend/reactivate and removal; transactional project audit events; project creator/last-admin safety guards | Live PostgreSQL integration execution in the target environment remains required. Project invitations remain part of the parent organization invitation flow. |
| Custom IAM policies | Policy documents, user/role attachments, exact action/resource evaluation, explicit Deny precedence, root break-glass behavior, policy audit events, guided console editor, generated JSON preview, effective-access simulator and two-user permission comparison | Conditional/ABAC policies, custom roles, caching and policy export remain future work. Run the custom IAM policy PostgreSQL integration test and access-comparison checks against the target database. |
| Organization member console | Backend member list, role changes, suspend/reactivate and removal | Console does not expose every backend action; add remove/suspend/reactivate controls with confirmation and self/owner safety. |
| Invitation console | Create/list/revoke/resend backend endpoints | Console needs revoke/resend controls and clear delivery/error state. |
| Quota console | Organization quota list and set-limit operation | Project-specific quota controls and historical metering charts are not a complete UI. `/usage` currently returns quota-ledger views, not a separate billing report. |
| Provisioning visibility | Project-scoped operation list and detail view, attempt history, failure reasons and guarded failed-cleanup retry; lifecycle events remain append-only | Dead-letter administration, operator recovery workflows for ambiguous provider outcomes and cross-resource activity views remain future work. |
| Host capacity | Linux CPU count, `/proc/meminfo`, configured volume filesystem, operator reserve values | Capacity is host-level telemetry, not a libvirt scheduler inventory of every existing guest or other workload. Mixed-use hosts need stronger accounting/agent discovery before overcommit policies are offered. |
| Host credentials | Enrollment token and bearer-authenticated HTTPS heartbeat | Credential rotation/revocation workflow and expiry policy. Treat the enrollment token as a bootstrap secret and protect host config files. |
| Regions | Free-form validated region IDs and exact-match placement | Managed region/zone catalogue, lifecycle/maintenance controls, capability metadata and migration of existing strings. |
| Local storage | QCOW2 overlay creation/deletion on a configured filesystem | Persistent volume service, attach/detach, resize, snapshots, backups, encryption policy, replication and cross-host storage. |
| Networking | VM attaches to a preconfigured libvirt network | Tenant networks, subnet/CIDR allocation, IPAM, routers, security groups, public IPs, DHCP lifecycle and OVN. |
| Images | Organization catalogue, immutable content-addressed QCOW2 versions, validated import and explicit mTLS distribution to a selected host | Automatic desired-image reconciliation, automatic catalogue-version selection during VM provisioning, signed publisher attestations and malware scanning. |

## Planned directories: why they exist and what belongs there

| Directory | Status | Intended ownership / do not duplicate |
|---|---|---|
| `internal/modules/audit/` | Implemented (read projection) | Tenant-scoped keyset-paginated API over IAM and inventory lifecycle streams. Keep source streams in their owning modules; additional domain sources and retention/export remain future work. |
| `internal/modules/iam/` | Implemented (RBAC + custom policy evaluator) | Exact permission-catalog actions, organization/project resource scopes, explicit Deny precedence and tenant-scoped attachments. ABAC, customer-defined roles and policy caching remain future work. |
| `internal/modules/images/` | Implemented | Organization-scoped catalogue, immutable versions, digest validation, publication/deprecation lifecycle and tenant isolation. Host transfer is owned by the host agent and operator CLI; do not accept arbitrary host paths. |
| `internal/modules/network/` | Planned | Tenant/project virtual networks, subnet/IPAM, routes, firewall/security groups and attachment lifecycle. |
| `internal/modules/organizations/` | Deliberately deferred | Organization aggregate currently belongs to `tenancy`; extract only when it reduces coupling and preserves IAM/RLS invariants. |
| `internal/modules/projects/` | Deliberately deferred | Project aggregate currently belongs to `tenancy` with authorization in `iam`; do not create a duplicate repository. |
| `internal/modules/regions/` | Planned | Managed region/zone catalogue and placement eligibility. |
| `internal/modules/scheduler/` | Deliberately deferred | Placement is currently owned by `compute` plus the provisioning worker/SQL function. A separate process is not required yet. |
| `internal/modules/storage/` | Planned | Persistent volumes and storage lifecycle; distinct from the current local VM boot-disk helper. |
| `internal/infrastructure/compute/libvirt/` | Planned refactor boundary | Provider-specific implementation is currently in `hostagent` and `provisioning`; move only with behavior-parity tests. |
| `internal/infrastructure/network/ovn/` | Planned | Future OVN adapter; no OVN control-plane calls exist. |
| `internal/infrastructure/storage/local/` | Planned refactor boundary | Current local QCOW2 operations are in `hostagent`; this folder is not a second implementation. |
| `internal/infrastructure/storage/ceph/` | Planned | Future Ceph adapter; no Ceph API or data path exists. |
| `internal/platform/errors/` | Planned | Shared stable error envelope/mapping only if it removes duplicated policy; current modules own domain errors. |
| `internal/platform/messaging/` | Planned | Broker abstraction if a real async consumer/publisher is adopted. Redis/RabbitMQ are in Compose but current Go provisioning and invitation outbox workflows use PostgreSQL directly. |
| `internal/platform/telemetry/` | Planned | Metrics/tracing exporters and instrumentation; current runtime primarily uses structured `slog`. |
| `cmd/scheduler/` | Deliberately deferred | No second process is needed while placement is invoked by the provisioning worker and serialized in PostgreSQL. |
| `api/proto/` | Deliberately deferred | Current host-agent protocol is HTTPS/JSON with mTLS; add `.proto` files only if gRPC is selected. |
| `web/` | Deliberately deferred | Current console lives under `internal/app/console/assets` and is embedded by Go. Do not create a parallel frontend until a build/deploy migration is planned. |
| `deploy/nginx/` | Operational scaffold | Example reverse proxy only; production TLS cert lifecycle, DNS, upstream hardening and deployment validation remain operator work. |
| `deploy/host-agent/` | Operational scaffold | Host-agent environment example and deployment notes; per-host certificates and secrets must be provisioned out of band. |
| `deploy/opentofu/` | Planned | Infrastructure-as-code modules; none are currently managed from this directory. |
| `configs/` | Documentation only | Runtime configuration is environment-based; no separate config file format is currently loaded. |
| `tests/e2e/` | Planned test suite | Browser/Keycloak end-to-end automation; current tests are Go package tests and smoke scripts. |
| `tests/integration/` | Planned central suite | Tests currently live beside packages; retain them there until centralized harness/fixtures have clear value. |
| `tests/security/` | Planned central suite | Security regression suite; RLS, TLS and authorization tests currently live with owning packages. |

## Concrete source-level issues addressed by the repository audit overlay

1. The `/api/v1` information response used the literal status `scaffold`; it now reports `ok`, with a router regression test.
2. The OpenAPI document did not fully document the registered quota/usage paths; the missing organization and project quota/usage operations and their input/view schemas were added. Keep router and OpenAPI synchronized on future changes.
3. The OpenAPI create-organization and create-project operations now have purpose-specific request schemas rather than an unrelated generic resource schema.
4. The architecture overview previously implied a broker-backed provisioning queue. It now accurately describes PostgreSQL job claiming/leases and the PostgreSQL-polled invitation outbox.
5. Local-console docs/root README previously fixed the port at 8080 even though the supervisor supports `HTTP_ADDR`; documentation now explains the printed/configured origin.
6. The local supervisor now reconciles the Keycloak public SPA redirect URI/Web Origin for `PUBLIC_APP_URL`, preserving PKCE S256 and existing entries. This handles persisted Keycloak volumes, where import JSON is not re-applied.
7. Resource-creation retries now submit one form-scoped idempotency key rather than generating a new key each time the request is submitted.
8. The quotas console no longer renders the quota endpoint a second time as if it were a distinct historical usage report.

## Production-hardening items not solved by this audit

These are real follow-up engineering tasks; passing current tests does not remove them:

- Add an explicit host-agent URL egress policy/allow-list and DNS/IP resolution policy before allowing untrusted organization administrators to register arbitrary endpoints. HTTPS syntax validation alone is not a destination trust policy.
- Decide and implement enrollment credential rotation/revocation, audit it, and define the response to a suspected token leak.
- Make capacity accounting aware of host CPU pinning/cgroups, existing guests and non-MyCloud workloads, or explicitly reserve dedicated hosts for MyCloud. Current telemetry is a host snapshot plus operator-configured reserves.
- Add heartbeat retry backoff/jitter and a clearly defined stale-host recovery/maintenance workflow.
- Implement browser token refresh or a deliberate re-authentication UX and a Keycloak end-session logout redirect; current browser token is short-lived and tab-scoped.
- Expand readiness checks to report the required dependencies for the configured operating mode. Current `/readyz` checks PostgreSQL; it does not prove Keycloak, mail delivery, host-agent reachability or worker health.
- Add browser E2E tests for Keycloak registration, email verification, invitation acceptance and a mock/real provision lifecycle.
- Add project quota UI, metering visualizations, richer operation history, audit exports/retention, and additional audit source streams.
- Add a tested production deployment path (TLS/reverse proxy, secret manager, backup/restore, HA, monitoring, rate limiting and disaster recovery).
- Redis/RabbitMQ currently add local infrastructure footprint without a Go messaging integration for these flows. Either wire them with a concrete use case and durable delivery semantics or make them optional in local startup profiles.

## Audit limitations

This document reflects the uploaded archive and static source inspection. It does not prove deployed configuration, live DNS/TLS, production authorization, actual multi-host placement, failover, capacity accuracy under mixed workloads, or a full real-browser E2E session. Run the project test and integration commands against the target environment after applying the overlay.


## Resource operation management

Project-scoped provisioning and cleanup operation history is exposed through `internal/modules/inventory/operations.go` and `internal/app/api/operation_handlers.go`. Immutable worker/queue events are recorded in `inventory.provisioning_job_events` by migration `00020`. Manual retry is intentionally limited to dead-lettered cleanup jobs; provisioning retries require fresh quota reservation and a separate recovery workflow.
