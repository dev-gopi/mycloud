#!/usr/bin/env bash
set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

if [[ ! -f .env ]]; then
    echo ".env is missing" >&2
    exit 1
fi

command -v docker >/dev/null 2>&1 || { echo "Docker is required" >&2; exit 1; }
command -v make >/dev/null 2>&1 || { echo "make is required" >&2; exit 1; }

set -a
source ./.env
set +a
: "${MIGRATION_DATABASE_URL:?MIGRATION_DATABASE_URL is required in .env}"

current_version="$(docker compose exec -T postgres \
    psql -X -A -t -v ON_ERROR_STOP=1 -U postgres -d mycloud \
    -c "SELECT COALESCE(MAX(version_id) FILTER (WHERE is_applied), 0) FROM public.goose_db_version")"
current_version="$(printf '%s' "$current_version" | tr -d '[:space:]')"
if [[ "$current_version" != "10" ]]; then
    echo "Refusing rollback: expected latest applied Goose migration 10, found '${current_version:-unknown}'." >&2
    echo "Roll back newer migrations deliberately before using this Phase 1.4.8 rollback." >&2
    exit 1
fi

cat <<'NOTICE'
DANGER: this fully rolls back migrations 00010 and 00009.
It removes tenant-wide RLS from organizations, organization memberships,
project memberships, invitations, IAM role bindings and audit events.
Phase 1.4.6 project RLS (migration 00008) remains enabled.
Stop the API and outbox worker, and take a database backup before continuing.
The RLS helper functions must be returned to mycloud_owner before Goose drops them.
NOTICE

read -r -p "Type ROLLBACK-1.4.8 to continue: " answer
if [[ "$answer" != "ROLLBACK-1.4.8" ]]; then
    echo "Rollback cancelled."
    exit 1
fi

# The helpers are owned by NOLOGIN mycloud_rls. The migration session can SET
# ROLE mycloud_owner, not mycloud_rls, so the PostgreSQL administrator returns
# the Phase 1.4.8 helpers to the migration owner before running the Down SQL.
docker compose exec -T postgres \
    psql -X -v ON_ERROR_STOP=1 -U postgres -d mycloud <<'SQL'
BEGIN;
ALTER FUNCTION app_private.is_active_organization_member(uuid) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.is_organization_creator(uuid) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.can_manage_organization(uuid) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.can_update_organization(uuid) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.is_invitation_recipient(uuid, text) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.matches_invitation_recipient_identity(text, bytea) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.can_accept_invitation(uuid, uuid) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.can_accept_invitation_role(uuid, uuid, uuid) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.has_current_invitation_token_for_organization(uuid) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.is_project_creator(uuid, uuid) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.can_manage_project_members(uuid, uuid) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.can_manage_organization_role_bindings(uuid) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.can_manage_organization_role_binding(uuid, uuid) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.can_invite_organization_role(uuid, uuid) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.can_manage_project_role_bindings(uuid, uuid) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.is_current_invitation(uuid, uuid, text, bytea) OWNER TO mycloud_owner;
ALTER FUNCTION app_private.guard_invitation_recipient_update() OWNER TO mycloud_owner;
COMMIT;
SQL

printf '
Rolling back corrective migration 00010...\n'
make migrate-down
printf '
Rolling back tenant RLS migration 00009...\n'
make migrate-down

remaining_version="$(docker compose exec -T postgres \
    psql -X -A -t -v ON_ERROR_STOP=1 -U postgres -d mycloud \
    -c "SELECT COALESCE(MAX(version_id) FILTER (WHERE is_applied), 0) FROM public.goose_db_version")"
remaining_version="$(printf '%s' "$remaining_version" | tr -d '[:space:]')"
if [[ "$remaining_version" != "8" ]]; then
    echo "Rollback verification failed: latest applied migration is '${remaining_version:-unknown}', expected 8." >&2
    exit 1
fi

echo "Phase 1.4.8 migrations 00009 and 00010 rolled back. Phase 1.4.6 project RLS (00008) remains."
