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
if [[ "$current_version" != "11" ]]; then
    echo "Refusing resource-quota rollback: expected latest applied migration 11, found '${current_version:-unknown}'." >&2
    echo "Back up the database and inspect later migrations before proceeding." >&2
    exit 1
fi

cat <<'NOTICE'
DANGER: this removes resource-quota limits, usage counters, reservations,
resource catalogue entries and quota IAM permissions by rolling back migration
00011 only. Migrations 00001-00010, including tenant-wide RLS, remain applied.
Stop API/workers and take a PostgreSQL backup before continuing.
NOTICE

read -r -p "Type ROLLBACK-RESOURCE-QUOTAS to continue: " answer
if [[ "$answer" != "ROLLBACK-RESOURCE-QUOTAS" ]]; then
    echo "Rollback cancelled."
    exit 1
fi

make migrate-down

remaining_version="$(docker compose exec -T postgres \
    psql -X -A -t -v ON_ERROR_STOP=1 -U postgres -d mycloud \
    -c "SELECT COALESCE(MAX(version_id) FILTER (WHERE is_applied), 0) FROM public.goose_db_version")"
remaining_version="$(printf '%s' "$remaining_version" | tr -d '[:space:]')"
if [[ "$remaining_version" != "10" ]]; then
    echo "Rollback verification failed: latest applied migration is '${remaining_version:-unknown}', expected 10." >&2
    exit 1
fi

echo "Resource-quota migration 00011 rolled back. Migrations 00001-00010 remain applied."
