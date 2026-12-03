#!/usr/bin/env bash
set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

if [[ ! -f .env ]]; then
    echo ".env is missing" >&2
    exit 1
fi

set -a
source ./.env
set +a
: "${MIGRATION_DATABASE_URL:?MIGRATION_DATABASE_URL is required in .env}"

cat <<'NOTICE'
Rollback will remove the Phase 1.4.8 policies and leave Phase 1.4.6 project RLS in place.
Stop the MyCloud API and outbox worker before continuing.
The PostgreSQL administrator is used only to return the Phase 1.4.8
SECURITY DEFINER helper functions to mycloud_owner so Goose can drop them.
NOTICE

read -r -p "Type ROLLBACK-1.4.8 to continue: " answer
if [[ "$answer" != "ROLLBACK-1.4.8" ]]; then
    echo "Rollback cancelled."
    exit 1
fi

# Security-definer functions were transferred to the NOLOGIN BYPASSRLS role.
# The migration login is intentionally unable to assume that role, so the
# PostgreSQL administrator restores ownership before Goose runs the Down SQL.
docker compose exec -T postgres \
    psql -X -v ON_ERROR_STOP=1 -U postgres -d mycloud <<'SQL'
DROP TRIGGER IF EXISTS trg_guard_invitation_recipient_update ON tenancy.invitations;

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
SQL

make migrate-down

echo "Phase 1.4.8 rolled back. Phase 1.4.6 project RLS remains enabled."
