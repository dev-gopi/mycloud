# MyCloud — Cloud Control Plane Foundation

MyCloud is a multi-tenant cloud control-plane foundation built as a Go modular monolith with PostgreSQL as its source of truth. The project is being delivered in incremental phases; the current local development snapshot includes organization/project tenancy, OIDC identity, invitations, IAM RBAC, database role separation, and tenant-wide PostgreSQL row-level security.

## Current implementation status

- **Phase 1.2:** Keycloak OIDC authentication and local identity synchronization.
- **Phase 1.3:** Organizations and projects.
- **Phase 1.4.1–1.4.4:** Invitations, acceptance/email delivery, membership management, and audit events.
- **Phase 1.4.5:** Scope-aware IAM RBAC authorization.
- **Phase 1.4.6:** Forced project RLS.
- **Phase 1.4.7:** Dedicated API, outbox-worker, migration, owner, and RLS-helper database roles.
- **Phase 1.4.8:** Organization, membership, invitation, IAM role-binding, and audit RLS. Apply and verify it with the script below before treating it as enabled in a local database.
- **Phase 1.5:** Organization/project resource quotas, reservation-backed usage accounting, atomic multi-resource reservations, idempotency, expiry handling, and quota administration/read APIs. Apply migration `00011` with `./scripts/apply-phase-1.5.sh`.

- **Phase 1.6:** Bounded background expiry of stale reservations through a dedicated worker database role; no VM provisioning or live metering is included.

## Local prerequisites

- Go 1.27.4 (see `go.mod` toolchain directive)
- Docker Engine and Docker Compose plugin
- `make`
- Linux/macOS shell with Bash

## Configure and run

```bash
./scripts/bootstrap-env.sh
./scripts/apply-phase-1.4.8.sh
```

`scripts/bootstrap-env.sh` generates a `.env` with random local credentials and correctly aligned API, worker and migration URLs. `.env.example` documents the required settings. Do not commit `.env`; preserve `INVITATION_ENCRYPTION_KEY` when encrypted outbox events are pending.

The apply script starts PostgreSQL, Redis and RabbitMQ, bootstraps the PostgreSQL roles, applies Goose migrations, transfers object ownership/grants, and runs unit, vet, race, integration and RLS tests. The script never deletes named volumes. GitHub Actions builds both runtime images and runs the same database-backed integration/RLS workflow on pushes and pull requests, including a rollback/reapply check.

## Useful commands

```bash
make test
make vet
go test -race ./...
make test-integration
make test-rls
make test-quota-integration
make migrate-status
```

Quota model and API details: [`docs/quotas/phase-1.5.md`](docs/quotas/phase-1.5.md). Security model and policy detail: [`docs/security/postgresql-rls.md`](docs/security/postgresql-rls.md). Phase 1.4.8 patch notes: [`PATCH_NOTES_PHASE_1_4_8.md`](PATCH_NOTES_PHASE_1_4_8.md). Release scope and remaining placeholders: [`RELEASE_READINESS_PHASE_1_4.md`](RELEASE_READINESS_PHASE_1_4.md).

## Security boundaries

- PostgreSQL is the source of truth; runtime roles are non-superuser and `NOBYPASSRLS`.
- `mycloud_app` cannot modify the IAM permission catalog or audit history. Its `identity.users` SELECT/INSERT/UPDATE privileges are column-scoped to OIDC synchronization and membership display; it cannot read unrelated identity timestamps or change account status or issuer/subject identifiers.
- `mycloud_worker` processes outbox events and uses a narrow invitation-validation predicate; it cannot read tenant invitation or organization rows directly.
- `mycloud_migrator` can explicitly `SET ROLE mycloud_owner`; neither runtime role nor `mycloud_owner` can assume `mycloud_rls`.
- `mycloud_rls` is `NOLOGIN`, has `BYPASSRLS`, and owns only reviewed `SECURITY DEFINER` helpers with fixed search paths and limited SELECT grants; its identity-table reads are limited to user ID, email, email-verification state, and account status.
- Tenant context uses transaction-local PostgreSQL settings. It prevents accidental unscoped access through repository code, but it is not a defense against arbitrary SQL execution under the API database role; parameterized SQL and application authorization remain mandatory.

## Status

The repository contains the Phase 1.4.8 tenant-security implementation and the Phase 1.5 quota/reservation foundation. Phase 1.5 is considered applied only after `./scripts/apply-phase-1.5.sh` completes successfully against the target database. Quota usage in this phase is reservation-backed accounting; live VM/storage/network metering and a production provisioning scheduler are subsequent phases.
