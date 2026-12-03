#!/usr/bin/env bash
set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

SQL_FILE="$ROOT_DIR/scripts/transfer-db-ownership.sql"

if [[ ! -f "$SQL_FILE" ]]; then
    echo "Ownership transfer SQL file is missing" >&2
    exit 1
fi

docker compose exec -T postgres \
    psql -X -v ON_ERROR_STOP=1 \
    -U postgres -d mycloud \
    < "$SQL_FILE"

echo "MyCloud ownership transfer completed."
