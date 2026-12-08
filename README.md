# MyCloud — Cloud Control Plane Foundation

MyCloud is a multi-tenant cloud control-plane foundation built as a Go modular monolith with PostgreSQL as its source of truth. The current implementation includes organization/project tenancy, OIDC identity, invitations, IAM RBAC, database role separation, tenant-wide PostgreSQL row-level security, resource quotas, reservation expiry, and tenant-scoped resource usage metering, and project-scoped resource inventory with lifecycle history.

## Current implementation status

- OIDC identity synchronization, organizations, projects, invitations, membership management, and audit events.
- Scope-aware IAM RBAC, organization IAM invitations and member administration, project member administration (list/add/role/suspend/reactivate/remove), a protected organization root user, a read-only security-auditor role, tenant-scoped custom IAM policies, policy attachments for users and roles, effective-access preview, dedicated least-privilege database roles, and PostgreSQL RLS for project and tenant data.
- Organization/project resource quotas, reservation-backed admission accounting, idempotency, and bounded expiry through a dedicated worker role.
- Project-scoped resource inventory with idempotent registration, quota-backed lifecycle transitions, and append-only audit history.
- Append-only resource measurement events, exact-decimal ingestion, hourly counter aggregation, current gauge projections, project quota reconciliation, and tenant-scoped audit history over IAM and inventory lifecycle streams.
- Durable provisioning/deletion jobs, an mTLS libvirt host agent, organization-owned compute host registration, capacity heartbeats, durable capacity reservations, and deterministic host placement.
- Organization-owned machine image catalogues, immutable content-addressed QCOW2 versions, validated operator imports, and explicit mTLS distribution of published images to a selected compute host.

## Local prerequisites

- Go 1.27.4 (see `go.mod` toolchain directive)
- Docker Engine and Docker Compose plugin
- `make`
- Linux/macOS shell with Bash

## Configure and run

```bash
./scripts/bootstrap-env.sh
./scripts/apply-platform.sh
```

`scripts/bootstrap-env.sh` generates a `.env` with random local credentials and correctly aligned API, worker and migration URLs. `.env.example` documents the required settings. Do not commit `.env`; preserve `INVITATION_ENCRYPTION_KEY` when encrypted outbox events are pending.

The apply script starts PostgreSQL, Redis and RabbitMQ, bootstraps the PostgreSQL roles, applies Goose migrations, transfers object ownership/grants, and runs unit, vet, race, integration and RLS tests. The script never deletes named volumes. GitHub Actions builds the API, outbox, quota-expiry and provisioning worker images, builds the standalone host-agent binary, and runs the database-backed integration/RLS workflow on pushes and pull requests. The host agent is built as a static Linux binary and deployed separately on a libvirt compute host; it is not placed in the control-plane Compose network or given direct database access.

## Useful commands

```bash
make test
make vet
go test -race ./...
make test-integration
make test-rls
make test-quota-integration
make test-metering-integration
make test-inventory-integration
make test-host-agent
make test-compute-integration
make build-host-agent
make build-provisioning-worker-image
make migrate-status
```

Quota model and API details: [`docs/quotas/resource-quotas.md`](docs/quotas/resource-quotas.md). Usage ingestion, aggregation and reconciliation: [`docs/metering/usage-metering.md`](docs/metering/usage-metering.md). Reservation expiry: [`docs/quotas/reservation-expiry.md`](docs/quotas/reservation-expiry.md). Resource inventory and lifecycle: [`docs/inventory/resource-inventory-and-lifecycle.md`](docs/inventory/resource-inventory-and-lifecycle.md). Security model and policy detail: [`docs/security/postgresql-rls.md`](docs/security/postgresql-rls.md).

## Security boundaries

- PostgreSQL is the source of truth; runtime roles are non-superuser and `NOBYPASSRLS`.
- `mycloud_app` cannot modify the IAM permission catalog or audit history. Its `identity.users` SELECT/INSERT/UPDATE privileges are column-scoped to OIDC synchronization and membership display; it cannot read unrelated identity timestamps or change account status or issuer/subject identifiers.
- `mycloud_worker` processes outbox events and uses a narrow invitation-validation predicate; it cannot read tenant invitation or organization rows directly.
- `mycloud_migrator` can explicitly `SET ROLE mycloud_owner`; neither runtime role nor `mycloud_owner` can assume `mycloud_rls`.
- The provisioning worker reaches a compute host only over HTTPS/mTLS. The host agent uses a dedicated unprivileged OS account and fixed libvirt operations; it does not expose shell or arbitrary command execution.
- `mycloud_rls` is `NOLOGIN`, has `BYPASSRLS`, and owns only reviewed `SECURITY DEFINER` helpers with fixed search paths and limited SELECT grants; its identity-table reads are limited to user ID, email, email-verification state, and account status.
- Tenant context uses transaction-local PostgreSQL settings. It prevents accidental unscoped access through repository code, but it is not a defense against arbitrary SQL execution under the API database role; parameterized SQL and application authorization remain mandatory.

## Status

The repository contains tenant security, quota/reservation accounting, reservation expiry, tenant-scoped resource usage metering, project-scoped resource inventory, PostgreSQL-backed durable resource provisioning jobs, and a KVM/libvirt host-management foundation. Compute infrastructure includes organization-dedicated host registration, one-time enrollment credentials, authenticated capacity heartbeats, per-resource capacity reservations, and deterministic placement within an exact region. Project IAM provides project-scoped member administration with append-only project membership audit events, active parent-organization membership enforcement, creator/last-admin protection, and a separate per-action rate limit. Audit and onboarding include normalized tenant-scoped audit history, an immutable organization root (the organization creator), read-only security-auditor access, and Keycloak reconciliation for self-registration and verified-email settings on existing volumes. Database changes are considered applied only after `./scripts/apply-platform.sh` completes successfully against the target database. The initial scheduler does not share hosts across organizations, automatically synchronize images to hosts, migrate VMs, or automatically fail over ambiguous operations. Published images can be explicitly distributed to a selected host by an operator over mTLS. Metering events are immutable measurements; reconciliation reports drift and does not rewrite quota allocation counters.

## Resource provisioning

The platform includes durable asynchronous provisioning and deletion jobs, a libvirt provider adapter and separately deployed mTLS host agent, host registration with capacity telemetry and opt-in dynamic placement, project IAM APIs and console workflows, an organization audit-history API and UI, a protected root-user model, organization/project IAM workflows, and tenant-scoped custom IAM policy documents and bindings with explicit-deny precedence. The browser console includes policy management, user/role attachments and an effective-access preview, plus a project-scoped Operations page with provisioning attempt history and guarded cleanup retry. See [the project IAM guide](docs/iam/project-membership-management.md), [the custom IAM policies guide](docs/iam/custom-policies.md), and [the IAM console guide](docs/iam/console-management.md), [the asynchronous provisioning guide](docs/provisioning/async-resource-provisioning.md), [the libvirt host-agent guide](docs/provisioning/libvirt-host-agent.md), and [the host registration and placement guide](docs/compute/host-registration-and-placement.md).

## Local browser console

The AWS-inspired vanilla JavaScript console is embedded into the Go API and served on the same origin. For the complete local flow (Keycloak registration, organization/project setup, IAM invitations, compute host registration, resource provisioning and usage views), see [the local console guide](docs/console/local-console.md).

```bash
./scripts/mycloud-dev.sh up       # start infrastructure, migrations, API and required workers
./scripts/mycloud-dev.sh status
./scripts/mycloud-dev.sh logs
./scripts/mycloud-dev.sh down     # stops services; preserves named volumes
```

Open the Console URL printed by `./scripts/mycloud-dev.sh up` (it follows `HTTP_ADDR`; the default is `http://127.0.0.1:8080/`). The supervisor reconciles the Keycloak realm registration/email-verification settings and public SPA client redirect/origin against `PUBLIC_APP_URL` while preserving PKCE S256. This also repairs existing Keycloak volumes without deleting user data. Mailpit is available at `http://127.0.0.1:8025/`.

## Repository implementation map

See [repository status and planned module boundaries](docs/architecture/repository-status.md) before adding new packages. That document distinguishes implemented capabilities, partial capabilities, deliberate extension points, and production-hardening work. Empty-directory markers are not proof that an adjacent feature is absent; for example, organization/project behavior belongs to `internal/modules/tenancy`, and placement currently belongs to `internal/modules/compute` plus the provisioning worker.


Resource operation detail, attempt history and safe cleanup retry are described in [Resource operation history](docs/provisioning/operation-history.md). For migration, ownership, and local verification steps, see [Resource operations installation](RESOURCE_OPERATIONS_INSTALL.md).


## Machine image operations

Machine images can be imported and validated with `make build-image-import`. Published content-addressed images can be copied to a compute host over the host agent's mTLS endpoint with `make build-image-distribute`. See [image catalogue](docs/compute/image-catalogue.md) and [image distribution](docs/compute/image-distribution.md) for the operator workflow.
