# Patch notes — Phase 1.4.5 IAM Authorization Engine

## Files added

- `internal/modules/iam/authorization.go` — scoped request types, validation, deny-by-default contract.
- `internal/modules/iam/repository.go` — PostgreSQL RBAC policy decision point.
- `internal/modules/iam/repository_test.go` — request validation and fail-closed unit tests.
- `internal/modules/iam/repository_integration_test.go` — PostgreSQL tests for organization/project scope, active state, and denial.
- `internal/app/api/authorization_middleware.go` — fail-closed organization/project route authorization middleware.
- `internal/app/api/authorization_middleware_test.go` — middleware and route authorization tests.
- `migrations/00007_iam_permission_catalog.sql` — adds organization member read permission for owner/admin roles.
- `scripts/iam-smoke-test.py` — real Keycloak owner/member authorization smoke test.
- `docs/iam/authorization-model.md` — permission evaluation semantics and route map.

## Files replaced

- `internal/app/api/router.go` — attaches permission middleware to organization, project, invitation and membership routes. Invitation acceptance remains token-authorized.
- `internal/app/api/server.go` — wires PostgreSQL IAM repository into the router.
- API router/handler tests — updated for explicit authorizer injection and fail-closed behavior.

## Compatibility

- No new Go module dependency is introduced.
- Existing database migrations 00001–00006 are unchanged.
- Apply migration 00007 before starting the new API because member listing and invitation listing now require `organizations.members.read`.
- The API router constructor now takes explicit membership-service and IAM-authorizer arguments; all in-repository callers in this patch are updated.

## Security semantics

- Deny by default.
- Active identity, active organization, active organization membership are mandatory.
- Project authorization additionally requires active project and active project membership.
- Project actions require an explicit project role binding. Organization roles do not implicitly grant project actions.
- Missing IAM configuration returns 503; authorization database errors return 503; an ordinary deny returns 403.
- Existing repository-level checks remain in place as defense in depth.

## Validation limitation

The packaging environment has Go 1.23.2, while this project requires Go 1.27.4. Go formatting and Python syntax checks were run here, but Go compilation and tests must be run in the user's Go 1.27.4 environment.
