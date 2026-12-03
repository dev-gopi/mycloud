#!/usr/bin/env bash
set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

if [[ ! -f .env ]]; then
  echo ".env is missing; refusing to apply migration." >&2
  exit 1
fi

set -a
source ./.env
set +a
: "${DATABASE_URL:?DATABASE_URL is required}"
: "${MIGRATION_DATABASE_URL:?MIGRATION_DATABASE_URL is required}"
: "${OUTBOX_DATABASE_URL:?OUTBOX_DATABASE_URL is required}"

printf '\n[1/5] Checking migration connection role...\n'
psql "$MIGRATION_DATABASE_URL" -X -v ON_ERROR_STOP=1 -Atc \
  "SELECT current_user" | grep -qx 'mycloud_owner' || {
    echo "MIGRATION_DATABASE_URL must connect with current_user=mycloud_owner." >&2
    exit 1
  }

printf '\n[2/5] Applying migration 00010...\n'
make migrate-up

printf '\n[3/5] Verifying policy helper privilege boundaries...\n'
psql "$MIGRATION_DATABASE_URL" -X -v ON_ERROR_STOP=1 <<'SQL'
DO $$
BEGIN
    IF NOT has_function_privilege(
        'mycloud_app',
        'app_private.can_read_project_role_bindings(uuid,uuid)',
        'EXECUTE'
    ) THEN
        RAISE EXCEPTION 'API cannot execute the narrow role-binding read wrapper';
    END IF;

    IF has_function_privilege(
        'mycloud_app',
        'app_private.has_project_permission(uuid,uuid,text)',
        'EXECUTE'
    ) THEN
        RAISE EXCEPTION 'API must not execute the low-level project permission helper';
    END IF;

END;
$$;

SELECT
    p.proname,
    pg_get_userbyid(p.proowner) AS function_owner,
    p.prosecdef AS security_definer,
    p.proconfig
FROM pg_proc p
JOIN pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname = 'app_private'
  AND p.proname IN (
    'can_read_project_role_bindings',
    'guard_organization_identity_immutable'
  )
ORDER BY p.proname;
SQL

printf '\n[4/5] Running unit, static and race checks...\n'
make fmt
make test
make vet
go test -race ./...

printf '\n[5/5] Running PostgreSQL integration and RLS checks...\n'
make test-integration
make test-rls

printf '\nPhase 1.4.8 RLS correction and verification completed.\n'
