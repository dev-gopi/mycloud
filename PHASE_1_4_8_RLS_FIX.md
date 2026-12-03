# MyCloud Phase 1.4.8 RLS correction

This corrective migration addresses two issues found after applying migration 00009:

1. Organization creation uses `INSERT ... RETURNING`. PostgreSQL applies the SELECT policy to returned rows. The creator check now compares the row's `created_by_user_id` directly to the transaction-local authenticated user. A trigger makes `id` and `created_by_user_id` immutable, so the creator predicate cannot be forged by a later update.
2. `iam.role_bindings` SELECT policy no longer invokes the restricted `has_project_permission` helper directly as `mycloud_app`. It uses `can_read_project_role_bindings`, a narrow fixed-permission SECURITY DEFINER wrapper owned by `mycloud_owner`. The API still cannot execute the low-level BYPASSRLS helper.

## Apply

Extract this overlay into the repository root. Keep `.env` and its secrets unchanged. Then run:

```bash
chmod +x scripts/apply-phase-1.4.8-rls-fix.sh
./scripts/apply-phase-1.4.8-rls-fix.sh
```

The script requires `MIGRATION_DATABASE_URL` to run with `current_user = mycloud_owner`, applies migration 00010, checks the helper privilege boundary, and runs unit, vet, race, integration, and RLS tests.

Migration 00009 is not rerun. No existing data is rewritten or deleted.

## Expected security boundary

- `mycloud_app` can execute `can_read_project_role_bindings(uuid, uuid)`.
- `mycloud_app` cannot execute `has_project_permission(uuid, uuid, text)` directly.
- The organization creator identity (`created_by_user_id`) and organization primary key cannot be changed by UPDATE.
- The migration runs as the non-login `mycloud_owner` role.

## Rollback

The Goose Down migration restores the Phase 1.4.8 pre-fix SELECT policies and drops the wrapper and trigger. That returns to the prior behavior (including the issues this correction addresses); use only as an emergency rollback.
