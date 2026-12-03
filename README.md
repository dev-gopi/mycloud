# MyCloud Phase 1.4.5 — IAM Authorization Engine

This patch adds a centralized, deny-by-default, scope-aware RBAC decision point and wires it into the authenticated API routes.

## Authorization model

- Subject: the synchronized local `identity.users.id`.
- Action: a permission key from `iam.permissions`.
- Scope: organization or project.
- Decision: allow only when the user and memberships are active and a matching role binding grants the requested permission.
- Organization permissions do not automatically grant project-scoped permissions. Project actions require an active project membership and an explicit project role binding.
- Missing authorizer configuration, database errors, malformed requests, and unknown permissions fail closed.

ABAC is not enabled in this phase. We are establishing the RBAC policy decision point first; attribute-based conditions will be added only after their attribute sources, trust boundaries, and policy semantics are explicitly designed.

## Apply

1. Extract this ZIP at the MyCloud repository root.
2. Run `make tidy`, `make fmt`, `make test`, `make vet`, and `go test -race ./...`.
3. Apply migration 00007 with `make migrate-up`.
4. Restart the API process.
5. Run `make test-integration`.
6. Run `python3 scripts/iam-smoke-test.py` after configuring the Keycloak redirect URI documented below.

## New migration

`00007_iam_permission_catalog.sql` adds `organizations.members.read` and grants it to the built-in organization owner and admin roles. Existing permissions are preserved.

## New authorization middleware

The API now injects an `iam.Authorizer` and guards organization, project, invitation, and membership routes with specific permission keys. A missing authorizer returns HTTP 503 instead of bypassing authorization.

## Development smoke test

Add this redirect URI to the `mycloud-web` Keycloak client:

- `http://127.0.0.1:8767/callback`
- Web origin: `http://127.0.0.1:8767`

Then run:

```bash
MYCLOUD_ORGANIZATION_ID=<organization-uuid> \
MYCLOUD_PROJECT_ID=<project-uuid> \
python3 scripts/iam-smoke-test.py
```

The script tests owner organization permissions and verifies that an ordinary organization member is denied an organization-management action. It does not print tokens.

## Security notes

- This is application-layer authorization, not a replacement for database row-level security.
- Repositories must continue to scope reads and writes by organization/project/resource ownership.
- Mutating domain operations should keep authorization and mutation in one transaction when a TOCTOU race would matter.
- The API middleware is an early gate. Existing repository-level checks remain defense in depth.
- Production database roles, RLS policies, break-glass access, authorization caching, ABAC, and policy administration are separate follow-up work.
