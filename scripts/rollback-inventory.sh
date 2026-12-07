#!/usr/bin/env bash
set -Eeuo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"
[[ -f .env ]] || { echo ".env is missing" >&2; exit 1; }
set -a; source ./.env; set +a
: "${MIGRATION_DATABASE_URL:?MIGRATION_DATABASE_URL is required in .env}"
cat <<'NOTICE'
This destructively rolls back inventory migration 00014 and removes all
resource inventory and lifecycle history. Stop API writes and provisioning
consumers before continuing. Quota reservations and metering remain in place.
NOTICE
read -r -p "Type ROLLBACK-INVENTORY to continue: " confirmation
[[ "$confirmation" == "ROLLBACK-INVENTORY" ]] || { echo "Rollback cancelled."; exit 1; }
GOOSE_VERSION="${GOOSE_VERSION:-v3.30.0}"
GOOSE=(go run "github.com/pressly/goose/v3/cmd/goose@${GOOSE_VERSION}" -dir migrations postgres "$MIGRATION_DATABASE_URL")
status="$("${GOOSE[@]}" status 2>&1)"; printf '%s\n' "$status"
latest="$(printf '%s\n' "$status" | sed -n '/Pending/! s/.* -- \(000[0-9][0-9]_[^ ]*\.sql\)$/\1/p' | tail -n 1)"
[[ "$latest" == "00014_resource_inventory_lifecycle.sql" ]] || { echo "Refusing rollback: latest migration is '${latest:-unknown}', not 00014." >&2; exit 1; }
"${GOOSE[@]}" down
make migrate-status
