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

set -a
source ./.env
set +a

: "${DATABASE_URL:?DATABASE_URL is required in .env}"
: "${OUTBOX_DATABASE_URL:?OUTBOX_DATABASE_URL is required in .env}"
: "${MIGRATION_DATABASE_URL:?MIGRATION_DATABASE_URL is required in .env}"
: "${MYCLOUD_WORKER_DB_PASSWORD:?MYCLOUD_WORKER_DB_PASSWORD is required in .env}"
: "${MYCLOUD_MIGRATOR_DB_PASSWORD:?MYCLOUD_MIGRATOR_DB_PASSWORD is required in .env}"

printf '\n[1/8] Starting PostgreSQL, Redis and RabbitMQ...\n'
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

printf '\n[2/8] Bootstrapping least-privilege database roles...\n'
./scripts/bootstrap-db-roles.sh

printf '\n[3/8] Applying outstanding migrations (Phase 1.5 is migration 00011)...\n'
make migrate-up

printf '\n[4/8] Reapplying ownership and runtime grants...\n'
./scripts/transfer-db-ownership.sh

printf '\n[5/8] Formatting and unit tests...\n'
make fmt
make test

printf '\n[6/8] Static analysis and race tests...\n'
make vet
go test -race ./...

printf '\n[7/8] Database integration tests...\n'
make test-integration

printf '\n[8/8] Tenant RLS, quota concurrency and privilege tests...\n'
make test-rls
make migrate-status

printf '\nPhase 1.5 apply and verification completed successfully.\n'
