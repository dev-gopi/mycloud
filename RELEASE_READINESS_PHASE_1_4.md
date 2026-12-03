# MyCloud Phase 1.4 release-readiness review

This review is based on the source archive supplied for review and the public `main` branch checked on 2026-12-03. It records the implemented scope and the remaining work; a successful local test run is still the acceptance evidence for a particular checkout/database.

## Implemented in the current source snapshot

| Area | Source evidence | Status |
|---|---|---|
| OIDC authentication and local identity sync | `internal/platform/authn`, `internal/modules/identity`, API identity middleware | Implemented |
| Organization/project tenancy | `internal/modules/tenancy/repository.go`, tenancy handlers and migrations 00002 | Implemented |
| Invitations and acceptance | Invitation services/repositories, migration 00003, encrypted transactional outbox, acceptance tests | Implemented |
| Membership management and audit | Membership repository/service/handlers, migration 00006, append-only audit triggers | Implemented |
| Scope-aware IAM RBAC | `internal/modules/iam`, API authorization middleware, migration 00007 | Implemented |
| Project RLS | Migration 00008 | Implemented |
| Database role separation | Bootstrap and ownership-transfer scripts; API, worker, migrator, owner and RLS helper roles | Implemented |
| Tenant-wide RLS | Migrations 00009 and 00010; forced RLS on seven tables including projects; tenant-context and invitation tests | Implemented in source; verify per database with apply/test script |
| Invitation test fixture sequencing | `PHASE_1_4_8_MEMBERSHIP_FIX.md` and updated IAM/tenancy integration tests | Included |

## Explicitly outside Phase 1.4

These directories are architectural placeholders, not finished product features:

- Compute/VM lifecycle and libvirt host-agent: `internal/modules/compute`, `internal/infrastructure/compute/libvirt`, `cmd/host-agent`.
- Networking/OVN and public IP allocation: `internal/modules/network`, `internal/infrastructure/network/ovn`.
- Block/object storage and image catalog: `internal/modules/storage`, `internal/modules/images`, `internal/infrastructure/storage`.
- Quotas, metering and billing: `internal/modules/quotas`, `internal/modules/metering`.
- Scheduler, provisioning and inventory: corresponding `internal/modules/*` directories and `cmd/scheduler` placeholders.
- Frontend, OpenAPI and protobuf API specifications are placeholders under `web/` and `api/`.

The presence of these directories should not be described as implemented functionality.

## Security boundaries and limitations

- The forced-RLS rollout protects `tenancy.organizations`, `tenancy.organization_memberships`, `tenancy.projects`, `tenancy.project_memberships`, `tenancy.invitations`, `iam.role_bindings`, and `audit.events`.
- Global identity records and global IAM role/permission catalogs are intentionally not tenant-row-scoped in this phase. Access to those objects is controlled by database grants and application authorization.
- Outbox events and rate-limit buckets are platform-wide operational tables, not part of the tenant-RLS table set.
- Tenant GUCs are transaction-local context provided by trusted API code. They prevent accidental unscoped queries but do not defend against arbitrary SQL execution under `mycloud_app`; parameterized SQL and application authorization remain required.
- `mycloud_rls` is `NOLOGIN` and `BYPASSRLS`; only reviewed `SECURITY DEFINER` functions should be owned by it, with fixed `search_path` and minimal SELECT grants. Its `identity.users` access is restricted to `id`, `email`, `email_verified`, and `status`.

## Release verification

Run against the target local database:

```bash
./scripts/apply-phase-1.4.8.sh
make migrate-status
make test-integration
make test-rls
```

The GitHub Actions workflow also runs Go unit/static/race checks and creates a disposable Compose PostgreSQL environment to apply the migrations and run integration/RLS tests.

## Current release hygiene fixes

- GitHub Actions runs Go formatting, unit tests, vet, race tests, builds both runtime images, applies migrations/roles in a disposable PostgreSQL environment, runs integration/RLS tests, and tests the Phase 1.4.8 rollback/reapply path.
- API `identity.users` SELECT/INSERT/UPDATE grants are column-level and match the OIDC synchronizer and membership display queries; unrelated timestamps cannot be read, and account status / OIDC subject identity cannot be changed by the API role. A database integration test exercises insert/upsert and verifies denied access to protected identity columns.
- Generated `outbox-worker` executable and Python bytecode are removed before publishing; `.gitignore` excludes them.
- The Phase 1.4.8 rollback verifies version 10 and reverts both 00010 and 00009, leaving Phase 1.4.6 project RLS (00008) active.
