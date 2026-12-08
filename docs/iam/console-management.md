# IAM policy administration in the console

The embedded console at `internal/app/console/assets/` is the browser-facing administration surface for custom IAM policies. The Go API remains authoritative for policy validation, attachment scope, access evaluation and audit history.

## Policy builder

Organization owners and administrators with `iam.policies.manage` can create, edit and delete custom policies. The guided editor supports:

- Organization or project scope.
- Multiple statements per policy.
- `Allow` and `Deny` effects.
- Optional statement IDs.
- Multiple exact permission-catalogue actions per statement.
- Multiple resource identifiers per statement.
- A generated, read-only JSON document preview.

The editor does not implement a second policy validator. The API validates action catalogue membership, resource scope, statement count, document size, reserved actions and attachment rules before persistence. Explicit `Deny` continues to override every matching `Allow`.

## Attachments

Policies can be attached to active organization members or compatible built-in roles at the policy's scope. The console lists current attachments and exposes detach controls to administrators. Role definitions remain system-managed; customer-defined roles are not part of this implementation.

## Access simulator

The single-action simulator calls `POST /organizations/{organizationID}/iam/evaluate`. The result includes the authorization reason:

- `matched_role_permission`: a built-in role grants the action.
- `matched_custom_policy`: a custom policy grants the action.
- `explicit_policy_deny`: a custom policy explicitly denies the action.
- `no_matching_role_or_policy`: no matching grant exists, so access is denied.

These descriptions are explanatory only. The authorization service's decision is the source of truth.

## User access comparison

The console can compare two active organization members against the same set of exact permission actions at organization or project scope. It calls `POST /organizations/{organizationID}/iam/compare` with two distinct subject IDs and between 1 and 100 actions.

The endpoint evaluates each action for each user through the same `iam.Authorizer` used by API middleware. It is read-only, performs no binding changes, and returns each user's decision and reason. An organization-level comparison omits `project_id`; a project-level comparison requires it.

The route requires `iam.policies.read`. The selected subjects are independently resolved by the authorizer inside their own tenant-scoped authorization transactions. The handler fails closed if any evaluation fails.

## Operational limits

The comparison endpoint is bounded to two subjects and at most 100 actions per request. The policy document remains limited by the IAM service's existing statement, action, resource and total document-size limits. The UI is not a replacement for server-side authorization or PostgreSQL RLS.
