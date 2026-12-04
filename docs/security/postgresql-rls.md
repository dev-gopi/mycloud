# PostgreSQL Row-Level Security

## Protected tables

Migration `00008` protects `tenancy.projects`. Migration `00009` extends forced RLS to:

- `tenancy.organizations`
- `tenancy.organization_memberships`
- `tenancy.project_memberships`
- `tenancy.invitations`
- `iam.role_bindings`
- `audit.events`

All seven tables use `ENABLE ROW LEVEL SECURITY` and `FORCE ROW LEVEL SECURITY`. The non-login `mycloud_owner` role has explicit maintenance policies; the API and worker do not inherit that role.

## Transaction-local tenant context

Every application query that touches an RLS-protected table must run inside a transaction and call:

```go
tx, err := dbscope.BeginTenantTx(ctx, pool, authenticatedUserID, organizationID)
```

or, when the caller already opened a transaction:

```go
if err := dbscope.SetTenantContext(ctx, tx, authenticatedUserID, organizationID); err != nil {
    return err
}
```

The helper uses PostgreSQL `set_config(..., true)`, equivalent to `SET LOCAL`. The setting lasts only for the current transaction and is automatically cleared on commit or rollback. Queries must execute on that same `pgx.Tx` connection. Never set these values on a pooled connection with session-level `SET`.

The `mycloud.user_id` value comes from the authenticated local identity. `mycloud.organization_id` is an optional scope hint; every policy still validates the user and the row's organization. A mismatched organization hint cannot expand access.

Invitation lookup additionally places only the SHA-256 token digest in `mycloud.invitation_token_hash`, transaction-locally. The invitation recipient must have an active local identity with a verified email matching the normalized invitation email. A token alone is not sufficient. The invitation UPDATE policy uses the pending row predicate for `USING`, then validates the proposed accepted/expired row against the same transaction-local token hash and verified identity in `WITH CHECK`; a `BEFORE UPDATE` trigger enforces immutable fields and the allowed state transition. A recipient can accept only the role encoded by that invitation; the RLS policy does not allow the recipient to substitute an owner/admin role.

## Authorization policy summary

| Table | Read | Write |
|---|---|---|
| Organizations | Active members, creator, or verified token-backed invitee (active org only) | Creator bootstrap; organization update permission |
| Organization memberships | Own membership or authorized manager/creator in the tenant | Creator bootstrap, authorized manager, or matching invitation acceptance |
| Project memberships | Own membership or project/organization member manager | Project/organization manager; invitation acceptance can only clear the recipient's old project memberships |
| Invitations | Organization manager or verified token-backed recipient | Manager administers; recipient may only accept or expire a pending invitation, with immutable metadata protected by a trigger |
| IAM role bindings | Subject, IAM binding manager, or permitted project reader | Dedicated `iam.role_bindings.manage` permission, creator bootstrap, or exact invitation role acceptance |
| Audit events | Tenant manager, actor, or target | Manager inserts only as the authenticated actor; no UPDATE/DELETE/TRUNCATE |
| Projects | Existing project policy from Project RLS | Existing project create/update/delete permissions |

Organization membership management and IAM role-binding management are separate permissions. `organizations.members.manage` does not by itself permit role-binding changes; those require `iam.role_bindings.manage` at the matching organization or project scope.

## Database role model

- `mycloud_app`: API runtime role; no `BYPASSRLS`, no schema ownership, and read-only access to IAM permission catalogs. `identity.users` SELECT is restricted to `id`, `issuer`, `subject`, `email`, `email_verified`, `display_name`, and `status`; INSERT/UPDATE are separately column-scoped to the OIDC synchronizer. The API cannot read unrelated identity timestamps or modify `status`, `issuer`, or `subject`.
- `mycloud_worker`: outbox worker; can claim/update outbox events and validate an invitation through one narrow security-definer predicate. It cannot directly SELECT invitations or organizations.
- `mycloud_migrator`: login used for migrations, with explicit `SET ROLE mycloud_owner` through `MIGRATION_DATABASE_URL`.
- `mycloud_owner`: `NOLOGIN`, `NOBYPASSRLS` owner/maintenance role. It cannot assume `mycloud_rls`.
- `mycloud_rls`: `NOLOGIN` security-definer owner with `BYPASSRLS` and SELECT-only access to the rows required by audited helper functions. On `identity.users`, it can read only `id`, `email`, `email_verified`, and `status`. No runtime role can assume it.

`mycloud_rls` is powerful by design. Keep it `NOLOGIN`, do not grant it to runtime/migration roles, and keep its table grants limited to the security-definer query dependencies. Review each SECURITY DEFINER function's fixed `search_path` and owner whenever adding a helper.

## Apply and verify

From the project root:

```bash
chmod +x scripts/apply-platform.sh
./scripts/apply-platform.sh
```

The script starts local dependencies, bootstraps database roles, applies migrations, transfers security-definer function ownership and least-privilege column grants, and runs unit, vet, race, integration and RLS checks.

The PostgreSQL-backed GitHub Actions job applies all migrations and ownership grants, runs unit/static/race/integration/RLS tests, then exercises a guarded rollback of migrations 00010 and 00009 and reapplies them. The ordinary Go CI job also builds both unprivileged runtime images.

The RLS integration tests verify:

1. No tenant rows are visible without transaction-local identity context.
2. Tenant A cannot read tenant B's organizations, memberships, projects, invitations or IAM bindings.
3. Cross-tenant membership, role-binding and audit inserts fail with SQLSTATE `42501`.
4. A verified invitee with the correct token can see the invitation and active organization; a different or unverified identity cannot.
5. An invitee cannot exchange a member invitation for an owner role.
6. The worker can call the invitation validation function but cannot directly select invitation rows.
7. Audit events are append-only and the API has no UPDATE/DELETE table privileges.
8. All seven tenant tables have forced RLS enabled, and project transaction context does not leak across pooled connections.

## Rollback

Migration `00009` is reversible, but the new SECURITY DEFINER helpers are transferred to `mycloud_rls` by the superuser ownership-transfer script. A rollback must first stop the API/worker and return those helper functions to `mycloud_owner`; use:

```bash
./scripts/rollback-tenant-rls.sh
```

Do not run `make migrate-down` directly after `scripts/transfer-db-ownership.sh`; the migration login is intentionally not allowed to assume the `BYPASSRLS` helper role.

## Threat-model limitation

Transaction-local custom settings are trusted application context. They prevent accidental unscoped queries and cross-tenant row access through normal repository code. They do not protect against arbitrary SQL execution under the application database role: a successful SQL injection could attempt to alter custom settings. Continue using parameterized SQL, never expose database credentials to customers, and retain IAM/service authorization. This is a database isolation boundary, not a replacement for application authorization.


## Resource inventory (Phase 1.8)

The `inventory.resources` and `inventory.lifecycle_events` tables use forced row-level security. The API can insert only `pending` resource records after the `inventory.resources.create` project permission check. Reads require `inventory.resources.read` or `inventory.resources.manage`. The API has no direct UPDATE/DELETE privilege on resource rows and no write privilege on lifecycle events. State changes go through the fixed-search-path `inventory.transition_resource` SECURITY DEFINER function, which locks the row and checks `inventory.resources.manage`. Lifecycle events are written by a SECURITY DEFINER trigger owned by `mycloud_owner`.
