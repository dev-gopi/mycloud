# Project membership management

## Scope

This module provides the project-level membership administration API using the `tenancy.project_memberships` table and project-scoped IAM role bindings. It does not add a second project membership source of truth or a project invitation store.

A target user must first become an active member of the parent organization through the existing organization invitation flow. An authorized project manager can then add that identity to a project with one of the existing project roles: `admin`, `developer` or `viewer`.

## API

All endpoints are under `/api/v1` and require OIDC authentication plus both API authorization and tenant RLS checks.

| Method | Path | Purpose | Permission |
|---|---|---|---|
| GET | `/organizations/{organizationID}/projects/{projectID}/members` | List project members and project roles | `projects.members.manage` or org `organizations.members.manage` |
| POST | `/organizations/{organizationID}/projects/{projectID}/members` | Add an active organization member | Member-management and `iam.role_bindings.manage` |
| PATCH | `/organizations/{organizationID}/projects/{projectID}/members/{memberUserID}/role` | Replace project role | `iam.role_bindings.manage` |
| POST | `/organizations/{organizationID}/projects/{projectID}/members/{memberUserID}/suspend` | Suspend project membership | `projects.members.manage` or org `organizations.members.manage` |
| POST | `/organizations/{organizationID}/projects/{projectID}/members/{memberUserID}/reactivate` | Reactivate a suspended membership | Same as suspend; parent organization membership must still be active |
| DELETE | `/organizations/{organizationID}/projects/{projectID}/members/{memberUserID}` | Soft-remove membership and delete project roles | Member-management and `iam.role_bindings.manage` |

List operations use UUID keyset pagination (`page_size`, `page_token`). The add request is `{ "user_id": "<uuid>", "role_key": "developer" }`. Role replacement uses the existing `{ "role_key": "viewer" }` body.

## Safety and consistency

- Every operation validates the active organization, active project, actor's active organization membership and the relevant scoped permission inside the repository transaction; middleware authorization is not the only check.
- Project membership does not grant organization access. An active parent organization membership is required to add and reactivate a project member.
- Project creator membership cannot be demoted, suspended or removed through this API.
- The final active project administrator cannot be demoted, suspended or removed.
- Mutations lock the project row so concurrent operations cannot each pass the final-administrator check independently.
- Role replacement deletes and inserts the scoped binding in one transaction. Removal soft-deletes the membership and deletes project-scoped role bindings; suspension preserves bindings for reactivation.
- Membership, role and status changes append immutable `audit.events` records in the same transaction. Existing organization and inventory audit streams remain separate in their source modules.
- Database RLS rechecks permission and active parent membership. The narrowly scoped `app_private.is_active_organization_member_for_project` function is owned by `mycloud_rls` after running `scripts/transfer-db-ownership.sql`.
- Requests are rate-limited per actor and action.

## Deployment and verification

1. Apply Goose migrations, including `00017_project_membership_management.sql`.
2. Re-run `scripts/transfer-db-ownership.sql` after migration so the new membership-check helper is owned by the restricted `mycloud_rls` role and retains only the intended identity-column access.
3. Deploy the API build. `server.Run` wires a separate PostgreSQL-backed rate limiter and project membership service.
4. Run `go test ./internal/modules/tenancy ./internal/app/api` with the repository's declared Go 1.27.4 toolchain. The PostgreSQL integration test in `internal/modules/tenancy/membership_integration_test.go` also requires `MYCLOUD_TEST_DATABASE_URL` and `MYCLOUD_TEST_CLEANUP_DATABASE_URL`.
5. Run `python3 scripts/check-openapi-routes.py` to verify router/OpenAPI parity.

The browser console does not yet include project team/member administration. This API is available to authorized clients; adding the console page/actions is a separate follow-up.
