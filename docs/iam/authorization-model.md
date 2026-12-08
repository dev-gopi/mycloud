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

The authorization repository combines role-based permissions with custom IAM policies:

1. The local identity exists and is active.
2. The organization membership and organization are active.
3. Project actions additionally require an active project and active project membership.
4. A role binding with the exact requested scope may grant the catalog permission.
5. Attached custom policy statements are matched by exact action key and scoped resource pattern.
6. An explicit custom-policy `Deny` overrides both role permissions and custom-policy `Allow` statements. Otherwise, either a matching role permission or policy `Allow` grants access. No matching grant means deny.
7. The organization root user is the protected break-glass principal and is not subject to identity-attached custom policy statements. The root identity remains protected from demotion, suspension and removal. This does not override service-level invariants, tenant isolation or platform controls.

Database errors are returned as errors and the HTTP middleware responds with 503; they are never converted to allow. Explicit denies are also terminal in middleware that supports an alternative permission path; they cannot be bypassed by a fallback permission check.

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

## Custom IAM policies

Custom policy documents are tenant-owned and can be organization-scoped or restricted to one project. They attach to one active organization user or a scope-compatible built-in role. Actions are exact keys from `iam.permissions`; action wildcards and IAM-administration actions are rejected. Resource patterns use MyCloud resource identifiers and can include only the supported trailing wildcard segments. See [custom IAM policies](custom-policies.md) for the document contract and APIs.

Policy administration remains role-managed (`iam.policies.read` and `iam.policies.manage`) and cannot be delegated by custom documents. Policy creation/update/attachment changes append immutable audit events in the same transaction. Policy bindings to users are checked for active organization membership and, for project policies, active project membership both in the service and in database RLS.

The browser console provides a guided custom-policy editor, a live effective-access simulator and a read-only comparison of two users across selected organization or project permissions. The API remains authoritative for policy validation and evaluation. ABAC conditions, resource tags, policy caching, customer-defined roles, service control policies and policy export are future work.


## Access explanations and comparison

The effective-access API reports a stable reason alongside the boolean decision: `matched_role_permission`, `matched_custom_policy`, `explicit_policy_deny`, or `no_matching_role_or_policy`. These reason values explain the decision path and do not change the result.

The user comparison endpoint accepts two distinct users, an organization or project scope, and up to 100 exact permission catalogue actions. Each subject/action pair is passed through the same `Authorizer` used by protected API routes. The endpoint is read-only and fails closed on evaluation errors. Project comparisons require an explicit project ID; organization-level results do not include one.
