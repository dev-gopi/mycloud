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

printf '\n[1/10] Starting PostgreSQL, Redis and RabbitMQ...\n'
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

printf '\n[2/10] Bootstrapping least-privilege database roles...\n'
./scripts/bootstrap-db-roles.sh

printf '\n[3/10] Applying outstanding database migrations...\n'
make migrate-up

printf '\n[4/10] Reapplying ownership and runtime grants...\n'
./scripts/transfer-db-ownership.sh

printf '\n[5/10] Formatting and unit tests...\n'
make fmt
make test

printf '\n[6/10] Static analysis and race tests...\n'
make vet
go test -race ./...

printf '\n[7/10] Database integration tests...\n'
make test-integration

printf '\n[8/10] RLS, quota concurrency, metering, inventory, worker and compute tests...\n'
make test-rls
make test-quota-expiry-worker
make test-provisioning
make test-compute-integration

printf '\n[9/10] Building API/worker images and checking migration status...\n'
make build-api-image
make build-quota-expiry-worker-image
make build-provisioning-worker-image
make build-host-agent
make migrate-status

printf '\n[10/10] Compute host scheduling migration and checks included.\n'
printf '\nPlatform apply and verification completed successfully.\n'
