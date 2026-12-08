# Custom IAM policies

## Purpose and boundaries

Customer-managed policy documents extend the existing MyCloud role/permission catalog without replacing RBAC. The authorization decision combines both systems:

- A role permission can allow an action.
- An attached custom policy can allow an action.
- Any matching custom-policy `Deny` wins over all matching role permissions and policy `Allow` statements.
- No matching role permission or policy allow means deny by default.
- The protected organization root user is a break-glass principal and is not locked out by identity-attached custom policies. Root remains subject to service invariants, tenant isolation and platform controls.

Policy administration is always role-managed. Custom policies cannot grant or deny the reserved IAM/ownership actions `iam.policies.manage`, `iam.policies.read`, `iam.role_bindings.manage`, `organizations.members.manage` or `organizations.delete`.

The browser console includes an IAM policies workspace for creating, editing and deleting policy documents, attaching policies to active organization/project users or matching-scope built-in roles, and detaching existing bindings. Its effective-access preview calls the same server-side authorization repository used by request middleware; it does not implement policy evaluation in JavaScript or grant access.

## Policy document

Version 1 uses an exact permission-catalog action and one or more organization/project resource patterns:

```json
{
  "version": "2026-12-07",
  "statements": [
    {
      "sid": "AllowComputeRead",
      "effect": "Allow",
      "actions": ["compute.instances.read"],
      "resources": [
        "mycloud:organization:292906f7-d3f4-4a29-88a2-702663486162:project:392906f7-d3f4-4a29-88a2-702663486163"
      ]
    }
  ]
}
```

Supported rules:

- `effect` is exactly `Allow` or `Deny`.
- Actions are exact keys present in `iam.permissions`. Action wildcards, `NotAction`, conditions and unknown keys are rejected.
- Resource identifiers must remain inside the policy's owning organization. A project-scoped policy is pinned to its `project_id`.
- Resource wildcards are allowed only as a complete trailing segment (`:*`, `:project:*`, or `:resource:*` as permitted by scope).
- A document is limited to 50 statements, 25 actions and 25 resources per statement, and 16 KiB after JSON encoding. An organization may store up to 250 policies, and each policy may have up to 500 attachments.
- Statement IDs are optional, unique within the document and limited to 64 characters.

## Attachments

A policy can attach to:

- An active organization user. For project policies, the user must also be an active member of the specified project.
- A built-in IAM role whose scope matches the policy scope (`organization` or `project`).

The service validates the user principal before insertion. RLS repeats the same active-membership check as a database boundary. During evaluation, suspended users, suspended project memberships, inactive organizations and inactive projects do not receive policy grants.

## API

All endpoints require OIDC authentication. Policy reads require `iam.policies.read`; mutations require `iam.policies.manage` at organization scope. RLS independently checks the same tenant and permission context.

| Method | Endpoint | Description |
|---|---|---|
| GET | `/api/v1/organizations/{organizationID}/iam/policies` | List organization and project policies |
| POST | Same endpoint | Create an organization or project policy |
| PATCH | `/api/v1/organizations/{organizationID}/iam/policies/{policyID}` | Replace document/description/name and increment revision |
| DELETE | Same policy endpoint | Delete policy and cascade its attachments |
| GET | `/api/v1/organizations/{organizationID}/iam/policies/{policyID}/bindings` | List user/role attachments |
| POST | Same bindings endpoint | Attach policy to a user or role |
| DELETE | `/api/v1/organizations/{organizationID}/iam/policies/bindings/{bindingID}` | Detach a policy |
| GET | `/api/v1/organizations/{organizationID}/iam/policies/catalog?scope_type=organization` | Read built-in roles and exact organization permission actions |
| GET | `/api/v1/organizations/{organizationID}/iam/policies/catalog?scope_type=project` | Read built-in project roles and project permission actions |
| POST | `/api/v1/organizations/{organizationID}/iam/evaluate` | Preview effective access for an active organization member and action |
| POST | `/api/v1/organizations/{organizationID}/iam/compare` | Compare up to 100 permissions for two active users at organization or project scope |

Create request example:

```json
{
  "scope_type": "project",
  "project_id": "392906f7-d3f4-4a29-88a2-702663486163",
  "name": "Project VM Reader",
  "description": "Read virtual machines in one project",
  "document": {
    "version": "2026-12-07",
    "statements": [
      {
        "sid": "ReadVMs",
        "effect": "Allow",
        "actions": ["compute.instances.read"],
        "resources": ["mycloud:organization:292906f7-d3f4-4a29-88a2-702663486162:project:392906f7-d3f4-4a29-88a2-702663486163"]
      }
    ]
  }
}
```

Attach request:

```json
{
  "principal_type": "user",
  "principal_id": "492906f7-d3f4-4a29-88a2-702663486164"
}
```

## Persistence and security

- `iam.policies` and `iam.policy_bindings` are tenant-scoped and protected by forced RLS.
- Policy create/update/delete/attach/detach and their audit event are committed in one transaction.
- Policy statements do not expose policy documents to the authorization middleware. The fixed-path `SECURITY DEFINER` evaluator returns only allow/deny booleans and is owned by `mycloud_rls` after the ownership-transfer script runs.
- The helper role has only the table reads needed to evaluate an authorization request. It does not have access to OIDC issuer/subject fields.
- Explicit Deny is terminal in middleware that offers an alternate role-based permission path; a fallback cannot bypass it.
- The transaction-local user and organization settings must match the evaluation target. A caller cannot evaluate another user by supplying an arbitrary user ID.
- The original root user is not subject to identity-attached custom policy statements, avoiding accidental root lockout.
- Audit actions remain append-only even if a future operator intentionally rolls back the policy tables.

## Verification

Run the focused unit and PostgreSQL integration tests with the repository Go 1.27.4 toolchain:

```bash
go test ./internal/modules/iam ./internal/app/api

set -a
source ./.env
set +a
MYCLOUD_TEST_DATABASE_URL="$DATABASE_URL" \
MYCLOUD_TEST_CLEANUP_DATABASE_URL="$MIGRATION_DATABASE_URL" \
go test ./internal/modules/iam -run TestCustomPolicyEvaluationIntegration -v

python3 scripts/check-openapi-routes.py
```

The PostgreSQL test exercises custom Allow, explicit Deny over an existing role permission, root protection and rejection of a project-policy attachment to a non-project member. It skips if `MYCLOUD_TEST_DATABASE_URL` is not set; the cleanup connection must authenticate as `mycloud_migrator` with `current_user` set to `mycloud_owner`.

## Out of scope

ABAC conditions, resource tags, customer-defined roles, service control policies, permission caching, policy version rollback and policy export are future capabilities. The guided browser editor, effective-access simulator and two-user permission comparison are implemented.


## Guided console editor

The console provides a guided statement builder for effects, exact permission actions and resource identifiers. It generates a read-only JSON preview and sends the resulting policy document to the same API validation path used by direct clients. The console also exposes the live effective-access simulator and a two-user permission comparison. See [IAM policy administration](console-management.md) for the browser workflow and endpoint contract.
