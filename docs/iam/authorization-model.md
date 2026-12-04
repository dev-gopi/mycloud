# MyCloud IAM authorization model — IAM authorization

## Policy decision tuple

Every API decision is evaluated as:

`subject + action + scope -> allow/deny`

The subject is the local `identity.users.id` created from the trusted OIDC `(issuer, subject)` pair. The client cannot choose the subject ID.

Actions are exact keys from `iam.permissions`, for example `organizations.members.read` or `compute.instances.create`.

Scopes are explicit:

- `organization`: `organization_id` is required and `project_id` must be empty.
- `project`: `project_id` is required. `organization_id` may be supplied as an additional constraint.

## Decision algorithm

The repository grants access only when all of the following are true:

1. The local identity exists and is active.
2. The organization membership exists and is active.
3. The organization exists and is active.
4. A role binding exists for the subject at the exact requested scope.
5. The binding's role has the exact requested permission in `iam.role_permissions`.
6. For project actions, the project exists and is active and the subject has an active `tenancy.project_memberships` row.

No matching row means deny. Database errors are returned as errors and the HTTP middleware responds with 503; they are never converted to allow.

## No implicit project inheritance

An organization owner/admin does not automatically receive project-scoped permissions merely by holding an organization role. Project actions require an explicit project role binding and active project membership. Project creation already creates the creator's project membership and project-admin binding.

This is intentionally conservative. If the product later requires organization-wide project administration, it should be expressed as a separately named permission/policy with explicit tests, not an accidental inheritance rule.

## Current route permission map

| Route | Permission | Scope |
|---|---|---|
| `GET /organizations/{id}` | `organizations.read` | Organization |
| `POST /organizations/{id}/projects` | `projects.create` | Organization |
| `GET /organizations/{id}/projects` | `projects.read` | Organization |
| `GET /projects/{id}` | `projects.read` | Project |
| `POST /organizations/{id}/invitations` | `organizations.members.manage` | Organization |
| `GET /organizations/{id}/invitations` | `organizations.members.read` | Organization |
| `DELETE /organizations/{id}/invitations/{invitationID}` | `organizations.members.manage` | Organization |
| `POST /organizations/{id}/invitations/{invitationID}/resend` | `organizations.members.manage` | Organization |
| `GET /organizations/{id}/members` | `organizations.members.read` | Organization |
| `PATCH /organizations/{id}/members/{userID}/role` | `iam.role_bindings.manage` | Organization |
| Suspend/reactivate/remove member | `organizations.members.manage` | Organization |

Organization creation/listing and invitation acceptance are special cases: organization creation establishes the initial owner binding; listing is restricted by the caller's own active memberships; invitation acceptance is authorized by a valid single-use invitation token plus an authenticated verified-email identity.

## Built-in organization roles

- `owner`: all currently seeded organization permissions, including `organizations.delete`.
- `admin`: all currently seeded organization permissions except `organizations.delete`.
- `member`: organization read and project listing permissions only.
- `billing_admin`: organization read and billing read permissions.

Migration 00007 adds `organizations.members.read` to owner and admin only.

## Defense in depth

The API middleware is an early authorization gate. Existing repository methods continue to validate organization membership and sensitive role transitions. Resource repositories must still constrain operations by organization/project/resource ownership. For high-risk mutations, the final authorization check and write must be performed in the same database transaction to prevent time-of-check/time-of-use races.

## Explicitly out of scope

This implementation implements RBAC. It does not yet implement ABAC, custom customer-defined policies, policy simulation, permission caching, resource tags, deny policies, database RLS or organization-wide project inheritance. Those features need separate threat models and migrations.
