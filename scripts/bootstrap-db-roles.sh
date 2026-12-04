#!/usr/bin/env bash
set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

if [[ ! -f .env ]]; then
    echo ".env is missing" >&2
    exit 1
fi

./scripts/ensure-quota-worker-env.sh

set -a
source "$ROOT_DIR/.env"
set +a

: "${MYCLOUD_WORKER_DB_PASSWORD:?Missing worker password}"
: "${MYCLOUD_QUOTA_WORKER_DB_PASSWORD:?Missing quota worker password}"
: "${MYCLOUD_MIGRATOR_DB_PASSWORD:?Missing migrator password}"

docker compose config --quiet

docker compose exec -T \
    -e "MYCLOUD_WORKER_DB_PASSWORD=$MYCLOUD_WORKER_DB_PASSWORD" \
    -e "MYCLOUD_QUOTA_WORKER_DB_PASSWORD=$MYCLOUD_QUOTA_WORKER_DB_PASSWORD" \
    -e "MYCLOUD_MIGRATOR_DB_PASSWORD=$MYCLOUD_MIGRATOR_DB_PASSWORD" \
    postgres \
    psql -X -v ON_ERROR_STOP=1 -U postgres -d mycloud \
    < "$ROOT_DIR/scripts/bootstrap-db-roles.sql"

echo "Database roles bootstrapped successfully."
