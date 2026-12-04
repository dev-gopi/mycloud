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
This destructively rolls back Phase 1.7 migration 00013 and removes all
metering metric catalogue, event and projection data. It returns the database
to migration 00012. Stop API writes before continuing. It does not remove
Docker volumes or roll back quotas/reservations.
NOTICE
read -r -p "Type ROLLBACK-USAGE-METERING to continue: " confirmation
if [[ "$confirmation" != "ROLLBACK-USAGE-METERING" ]]; then
    echo "Rollback cancelled."
    exit 1
fi

GOOSE_VERSION="${GOOSE_VERSION:-v3.30.0}"
GOOSE=(go run "github.com/pressly/goose/v3/cmd/goose@${GOOSE_VERSION}" -dir migrations postgres "$MIGRATION_DATABASE_URL")
status="$("${GOOSE[@]}" status 2>&1)"
printf '%s\n' "$status"
latest_applied="$(printf '%s\n' "$status" | sed -n '/Pending/! s/.* -- \(000[0-9][0-9]_[^ ]*\.sql\)$/\1/p' | tail -n 1)"
if [[ "$latest_applied" != "00013_resource_usage_metering.sql" ]]; then
    echo "Refusing rollback: latest applied migration is '${latest_applied:-unknown}', not 00013_resource_usage_metering.sql." >&2
    exit 1
fi
"${GOOSE[@]}" down

status="$("${GOOSE[@]}" status 2>&1)"
printf '%s\n' "$status"
latest_applied="$(printf '%s\n' "$status" | sed -n '/Pending/! s/.* -- \(000[0-9][0-9]_[^ ]*\.sql\)$/\1/p' | tail -n 1)"
if [[ "$latest_applied" != "00012_quota_expiry_worker.sql" ]]; then
    echo "Unexpected migration state after Phase 1.7 rollback: '${latest_applied:-unknown}' (expected 00012)." >&2
    exit 1
fi

echo "Phase 1.7 metering rollback completed; database is at migration 00012."
