# Database permission hotfix

The inventory integration test exposed an RLS policy that called
`app_private.has_organization_permission(uuid, text)` directly as
`mycloud_app`. The ownership-transfer script correctly revokes that direct
permission because the function is owned by the `mycloud_rls` BYPASSRLS helper.

The fix adds migration `00021_audit_policy_helper_privileges.sql`. It creates
fixed-purpose owner-owned wrappers for audit reads, IAM policy reads and IAM
policy writes, then updates the affected RLS policies. The API receives
EXECUTE only on those wrappers. The low-level helper remains inaccessible to
runtime application roles.

Apply the fix without deleting database volumes:

```bash
cd ~/workspace/mycloud
./scripts/mycloud-dev.sh down
./scripts/mycloud-dev.sh up
```

Then run:

```bash
set -a
source .env
set +a

MYCLOUD_TEST_DATABASE_URL="$DATABASE_URL" \
MYCLOUD_TEST_CLEANUP_DATABASE_URL="$MIGRATION_DATABASE_URL" \
go test ./internal/modules/inventory \
  -run TestInventoryLifecycleRLSAndAuditIntegration -count=1 -v
```

Do not grant `mycloud_app` EXECUTE on `has_organization_permission` and do not
grant membership in `mycloud_rls` to any login role. See
`docs/database/rls-helper-privileges.md` for the privilege model.
