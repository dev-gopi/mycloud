#!/usr/bin/env bash
set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

if [[ ! -f .env ]]; then
    echo ".env is missing. Run ./scripts/bootstrap-env.sh first." >&2
    exit 1
fi

command -v docker >/dev/null 2>&1 || { echo "Docker is required" >&2; exit 1; }
command -v make >/dev/null 2>&1 || { echo "make is required" >&2; exit 1; }
command -v go >/dev/null 2>&1 || { echo "Go is required" >&2; exit 1; }
command -v python3 >/dev/null 2>&1 || { echo "Python 3 is required" >&2; exit 1; }

# Integrate and validate the Phase 1.6 source/configuration changes before
# touching credentials, database roles, or migrations. The patcher is
# idempotent, so this also safely completes a previous interrupted install.
python3 ./scripts/apply-phase-1.6-overlay.py

./scripts/ensure-quota-worker-env.sh

set -a
source ./.env
set +a
: "${DATABASE_URL:?DATABASE_URL is required in .env}"
: "${OUTBOX_DATABASE_URL:?OUTBOX_DATABASE_URL is required in .env}"
: "${QUOTA_WORKER_DATABASE_URL:?QUOTA_WORKER_DATABASE_URL is required in .env}"
: "${MIGRATION_DATABASE_URL:?MIGRATION_DATABASE_URL is required in .env}"
: "${MYCLOUD_WORKER_DB_PASSWORD:?MYCLOUD_WORKER_DB_PASSWORD is required in .env}"
: "${MYCLOUD_QUOTA_WORKER_DB_PASSWORD:?MYCLOUD_QUOTA_WORKER_DB_PASSWORD is required in .env}"
: "${MYCLOUD_MIGRATOR_DB_PASSWORD:?MYCLOUD_MIGRATOR_DB_PASSWORD is required in .env}"

printf '\n[1/9] Starting PostgreSQL, Redis and RabbitMQ...\n'
docker compose up -d postgres redis rabbitmq
ready=0
for attempt in $(seq 1 60); do
    if docker compose exec -T postgres pg_isready -U postgres -d postgres >/dev/null 2>&1; then
        ready=1
        break
    fi
    sleep 2
done
if [[ "$ready" != "1" ]]; then
    echo "PostgreSQL did not become ready. Inspect: docker compose logs postgres" >&2
    exit 1
fi

printf '\n[2/9] Bootstrapping least-privilege database roles...\n'
./scripts/bootstrap-db-roles.sh

printf '\n[3/9] Applying outstanding migrations (Phase 1.6 is migration 00012)...\n'
make migrate-up

printf '\n[4/9] Reapplying ownership and runtime grants...\n'
./scripts/transfer-db-ownership.sh

printf '\n[5/9] Formatting and unit tests...\n'
make fmt
make test

printf '\n[6/9] Static analysis and race tests...\n'
make vet
go test -race ./...

printf '\n[7/9] Database integration tests...\n'
make test-integration

printf '\n[8/9] RLS, quota concurrency, worker privilege and expiry tests...\n'
make test-rls
make test-quota-expiry-worker

printf '\n[9/9] Building the quota expiry worker image and checking migration status...\n'
make build-quota-expiry-worker-image
make migrate-status

printf '\nPhase 1.6 apply and verification completed successfully.\n'
