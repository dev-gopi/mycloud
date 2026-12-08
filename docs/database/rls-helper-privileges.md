# Audit and IAM RLS helper privileges

## Why this exists

The API database role (`mycloud_app`) must not execute the low-level
`app_private.has_organization_permission(uuid, text)` function directly. That
function is owned by `mycloud_rls`, a non-login role with `BYPASSRLS`, and is
reserved for reviewed security-definer code.

The earlier audit and custom-IAM row-level security policies called that
function directly. During an audit insert, PostgreSQL evaluated the policy and
rejected the call with `permission denied for function
has_organization_permission`.

## Corrected execution path

Migration `00021_audit_policy_helper_privileges.sql` adds three fixed-purpose
`SECURITY DEFINER` wrappers owned by `mycloud_owner`:

- `app_private.can_read_audit_events(uuid)`
- `app_private.can_read_iam_policies(uuid)`
- `app_private.can_manage_iam_policies(uuid)`

Each wrapper accepts only an organization ID and uses one hard-coded
permission key. There is deliberately no generic wrapper that accepts an
arbitrary permission string. The migration updates the audit and custom-IAM
RLS policies to call these wrappers.

The ownership-transfer script verifies that the wrappers remain owned by
`mycloud_owner`, use `search_path = pg_catalog`, and are executable by
`mycloud_app`. It also verifies that `mycloud_app` cannot execute the
low-level helper directly. The application is not granted membership in
`mycloud_rls` and must never be granted `SET ROLE` access to it.

## Apply

The normal development startup applies the migration and reapplies database
ownership and runtime grants:

```bash
./scripts/mycloud-dev.sh down
./scripts/mycloud-dev.sh up
```

Do not remove PostgreSQL named volumes. Do not manually grant EXECUTE on
`has_organization_permission` to `mycloud_app`, and do not grant the
`mycloud_rls` role to the application or migration roles.

## Verify

Run the focused PostgreSQL integration test after startup:

```bash
set -a
source .env
set +a

MYCLOUD_TEST_DATABASE_URL="$DATABASE_URL" \
MYCLOUD_TEST_CLEANUP_DATABASE_URL="$MIGRATION_DATABASE_URL" \
go test ./internal/modules/inventory \
  -run TestInventoryLifecycleRLSAndAuditIntegration -count=1 -v
```

The test verifies that `mycloud_app` cannot execute the low-level helper,
can execute all three narrow wrappers, and can create an organization whose
`organization.created` audit event is appended successfully. It continues to
exercise project scoping and immutable operation history.

Migration `00021` is intentionally forward-only. Rolling back to policies
that invoke the restricted low-level helper directly would reintroduce the
privilege failure.


## Image catalogue predicates

Migration `00022` adds two fixed-purpose image predicates:

- `app_private.can_read_images(uuid)`
- `app_private.can_manage_images(uuid)`

They are owned by `mycloud_owner`, use a fixed `pg_catalog` search path, and
compare the requested organization with the transaction-local organization
context before invoking the organization permission helper. The ownership
script therefore grants `mycloud_owner` execute permission on
`app_private.current_organization_id()` as well as the narrowly scoped
organization/project permission helpers. This helper only reads the
transaction-local setting; it does not grant `mycloud_owner` membership in
`mycloud_rls` or expose the permission helper to `mycloud_app`.

The ownership-transfer assertions check this dependency whenever the image
catalogue exists, so a missing grant fails startup rather than surfacing later
as an image-list or image-create permission error.
