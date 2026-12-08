SHELL := /usr/bin/env bash
.DEFAULT_GOAL := help

# Do not import .env globally: tests and tooling must run with an isolated environment.
# Docker Compose reads .env automatically; commands that need Go config source it explicitly.

GO ?= go
GOOSE_VERSION := v3.30.0
MIGRATIONS_DIR := migrations

.PHONY: help check-tools env infra-up infra-down infra-logs infra-ps identity-up identity-down identity-mail-up mail-up mail-down mail-logs \
        run-api run-outbox-worker test test-integration test-rls test-quota-integration test-metering-integration test-inventory-integration test-image-integration race vet fmt tidy migrate-up migrate-down migrate-status db-shell \
        dev-up dev-down dev-status dev-logs redis-shell rabbitmq-logs build-api-image build-outbox-worker-image build-quota-expiry-worker-image run-quota-expiry-worker test-quota-expiry-worker build-provisioning-worker-image run-provisioning-worker test-provisioning build-host-agent run-host-agent test-host-agent test-compute-integration build-image-import build-image-distribute clean-dev

help: ## Show available commands
	@grep -E '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "\033[36m%-20s\033[0m %s\n", $$1, $$2}'

check-tools: ## Verify local development tools
	@command -v go >/dev/null || (echo "Go is required" && exit 1)
	@command -v docker >/dev/null || (echo "Docker Engine is required" && exit 1)
	@docker compose version >/dev/null || (echo "Docker Compose plugin is required" && exit 1)
	@echo "Go: $$(go version)"
	@echo "Docker: $$(docker --version)"
	@docker compose version

env: ## Create a local .env if it does not exist
	@test -f .env || ./scripts/bootstrap-env.sh

infra-up: env ## Start PostgreSQL, Redis and RabbitMQ
	docker compose up -d postgres redis rabbitmq

infra-down: ## Stop local dependencies (keeps named volumes)
	docker compose stop postgres redis rabbitmq

infra-logs: ## Follow dependency logs
	docker compose logs -f postgres redis rabbitmq

infra-ps: ## Show dependency status
	docker compose ps

identity-up: env ## Start local Keycloak development instance
	docker compose --profile identity up -d keycloak

identity-mail-up: env ## Start Keycloak and Mailpit for self-registration/email verification tests
	docker compose --profile identity --profile mail up -d keycloak mailpit

identity-down: ## Stop local Keycloak
	docker compose stop keycloak

mail-up: env ## Start local Mailpit SMTP capture
	docker compose --profile mail up -d mailpit

mail-down: ## Stop local Mailpit
	docker compose stop mailpit

mail-logs: ## Follow Mailpit logs
	docker compose logs -f mailpit

run-api: env ## Run the Go API locally
	@set -a; source ./.env; set +a; $(GO) run ./cmd/api

dev-up: ## Start the full local MyCloud console, API and required workers
	./scripts/mycloud-dev.sh up

dev-down: ## Stop local MyCloud processes and dependencies (preserves volumes)
	./scripts/mycloud-dev.sh down

dev-status: ## Show local MyCloud process and dependency status
	./scripts/mycloud-dev.sh status

dev-logs: ## Follow local MyCloud Go process logs
	./scripts/mycloud-dev.sh logs

run-quota-expiry-worker: env ## Run the quota reservation expiry worker
	@set -a; source ./.env; set +a; $(GO) run ./cmd/worker/quota-expiry

run-outbox-worker: env ## Run the invitation email outbox worker
	@set -a; source ./.env; set +a; $(GO) run ./cmd/worker/outbox

run-provisioning-worker: env ## Run the asynchronous resource provisioning worker
	@set -a; source ./.env; set +a; $(GO) run ./cmd/worker/provisioning

build-host-agent: ## Build the Linux libvirt host-agent binary
	@mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -trimpath -ldflags="-s -w" -o dist/mycloud-host-agent ./cmd/host-agent

run-host-agent: env ## Run the libvirt host agent (requires Linux libvirt host and mTLS files)
	@set -a; source ./.env; set +a; $(GO) run ./cmd/host-agent

test-host-agent: ## Run host-agent and libvirt provider unit tests
	$(GO) test -count=1 -v ./internal/hostagent ./internal/modules/provisioning

build-api-image: ## Build the unprivileged MyCloud API runtime image
	docker build --target api-runtime -t mycloud-api:local .

build-quota-expiry-worker-image: ## Build the unprivileged quota expiry worker runtime image
	docker build --target quota-expiry-worker-runtime -t mycloud-quota-expiry-worker:local .

build-outbox-worker-image: ## Build the unprivileged outbox worker runtime image
	docker build --target outbox-worker-runtime -t mycloud-outbox-worker:local .

build-provisioning-worker-image: ## Build the unprivileged provisioning worker runtime image
	docker build --target provisioning-worker-runtime -t mycloud-provisioning-worker:local .

test: ## Run unit tests
	$(GO) test ./...

test-provisioning: ## Run provisioning worker unit tests
	$(GO) test -count=1 -v ./internal/modules/provisioning

test-integration: env ## Run PostgreSQL integration tests against DATABASE_URL
	@set -a; source ./.env; set +a; test -n "$$OUTBOX_DATABASE_URL" && test -n "$$QUOTA_WORKER_DATABASE_URL" && test -n "$$MIGRATION_DATABASE_URL" && MYCLOUD_TEST_DATABASE_URL="$$DATABASE_URL" MYCLOUD_TEST_WORKER_DATABASE_URL="$$OUTBOX_DATABASE_URL" MYCLOUD_TEST_QUOTA_WORKER_DATABASE_URL="$$QUOTA_WORKER_DATABASE_URL" MYCLOUD_TEST_CLEANUP_DATABASE_URL="$$MIGRATION_DATABASE_URL" $(GO) test -count=1 ./...

test-rls: env ## Run PostgreSQL project, tenant and quota RLS integration tests
	@set -a; source ./.env; set +a; MYCLOUD_TEST_DATABASE_URL="$$DATABASE_URL" MYCLOUD_TEST_WORKER_DATABASE_URL="$$OUTBOX_DATABASE_URL" MYCLOUD_TEST_CLEANUP_DATABASE_URL="$$MIGRATION_DATABASE_URL" $(GO) test -count=1 -v ./internal/modules/tenancy -run '^(TestProjectRLSIsolationIntegration|TestTenantRLSIntegration)$$'
	@set -a; source ./.env; set +a; MYCLOUD_TEST_DATABASE_URL="$$DATABASE_URL" MYCLOUD_TEST_CLEANUP_DATABASE_URL="$$MIGRATION_DATABASE_URL" $(GO) test -count=1 -v ./internal/modules/quotas -run '^TestQuotaReservationAndTenantIsolationIntegration$$'
	@set -a; source ./.env; set +a; MYCLOUD_TEST_DATABASE_URL="$$DATABASE_URL" MYCLOUD_TEST_CLEANUP_DATABASE_URL="$$MIGRATION_DATABASE_URL" $(GO) test -count=1 -v ./internal/modules/metering -run '^TestUsageMeteringIngestionAggregationAndReconciliationIntegration$$'
	@set -a; source ./.env; set +a; MYCLOUD_TEST_DATABASE_URL="$$DATABASE_URL" MYCLOUD_TEST_CLEANUP_DATABASE_URL="$$MIGRATION_DATABASE_URL" $(GO) test -count=1 -v ./internal/modules/inventory -run '^TestInventoryLifecycleRLSAndAuditIntegration$$'

test-quota-expiry-worker: env ## Run the quota expiry worker privilege/integration test
	@set -a; source ./.env; set +a; MYCLOUD_TEST_DATABASE_URL="$$DATABASE_URL" MYCLOUD_TEST_QUOTA_WORKER_DATABASE_URL="$$QUOTA_WORKER_DATABASE_URL" MYCLOUD_TEST_CLEANUP_DATABASE_URL="$$MIGRATION_DATABASE_URL" $(GO) test -count=1 -v ./internal/modules/quotas -run '^TestQuotaExpiryWorkerIntegration$$'

test-quota-integration: env ## Run PostgreSQL quota and reservation integration tests
	@set -a; source ./.env; set +a; MYCLOUD_TEST_DATABASE_URL="$$DATABASE_URL" MYCLOUD_TEST_CLEANUP_DATABASE_URL="$$MIGRATION_DATABASE_URL" $(GO) test -count=1 -v ./internal/modules/quotas -run '^TestQuotaReservationAndTenantIsolationIntegration$$'

test-metering-integration: env ## Run PostgreSQL usage metering integration tests
	@set -a; source ./.env; set +a; MYCLOUD_TEST_DATABASE_URL="$$DATABASE_URL" MYCLOUD_TEST_CLEANUP_DATABASE_URL="$$MIGRATION_DATABASE_URL" $(GO) test -count=1 -v ./internal/modules/metering -run '^TestUsageMeteringIngestionAggregationAndReconciliationIntegration$$'

test-inventory-integration: env ## Run PostgreSQL inventory lifecycle, audit and RLS integration tests
	@set -a; source ./.env; set +a; MYCLOUD_TEST_DATABASE_URL="$$DATABASE_URL" MYCLOUD_TEST_CLEANUP_DATABASE_URL="$$MIGRATION_DATABASE_URL" $(GO) test -count=1 -v ./internal/modules/inventory -run '^TestInventoryLifecycleRLSAndAuditIntegration$$'

test-image-integration: env ## Run image catalogue, immutable version and tenant RLS integration tests
	@set -a; source ./.env; set +a; MYCLOUD_TEST_DATABASE_URL="$$DATABASE_URL" MYCLOUD_TEST_CLEANUP_DATABASE_URL="$$MIGRATION_DATABASE_URL" $(GO) test -count=1 -v ./internal/modules/images -run '^TestImageCatalogueRLSAndImmutableVersionsIntegration$$'

test-compute-integration: env ## Run host registration, heartbeat and concurrent placement integration tests
	@set -a; source ./.env; set +a; MYCLOUD_TEST_DATABASE_URL="$$DATABASE_URL" MYCLOUD_TEST_WORKER_DATABASE_URL="$$OUTBOX_DATABASE_URL" MYCLOUD_TEST_CLEANUP_DATABASE_URL="$$MIGRATION_DATABASE_URL" $(GO) test -count=1 -v ./internal/modules/compute -run '^TestComputePlacementCapacityReservationIntegration$$'

race: ## Run tests with the race detector
	$(GO) test -race ./...

vet: ## Run go vet
	$(GO) vet ./...

fmt: ## Format Go source
	gofmt -w $$(find cmd internal -name '*.go' -type f)

tidy: ## Resolve and tidy Go dependencies
	$(GO) mod tidy

migrate-up: env ## Apply database migrations
	@set -a; source ./.env; set +a; test -n "$$MIGRATION_DATABASE_URL" || { echo "MIGRATION_DATABASE_URL is required"; exit 1; }; $(GO) run github.com/pressly/goose/v3/cmd/goose@$(GOOSE_VERSION) -dir $(MIGRATIONS_DIR) postgres "$$MIGRATION_DATABASE_URL" up

migrate-down: env ## Roll back the most recent migration
	@set -a; source ./.env; set +a; test -n "$$MIGRATION_DATABASE_URL" || { echo "MIGRATION_DATABASE_URL is required"; exit 1; }; $(GO) run github.com/pressly/goose/v3/cmd/goose@$(GOOSE_VERSION) -dir $(MIGRATIONS_DIR) postgres "$$MIGRATION_DATABASE_URL" down

migrate-status: env ## Show migration status
	@set -a; source ./.env; set +a; test -n "$$MIGRATION_DATABASE_URL" || { echo "MIGRATION_DATABASE_URL is required"; exit 1; }; $(GO) run github.com/pressly/goose/v3/cmd/goose@$(GOOSE_VERSION) -dir $(MIGRATIONS_DIR) postgres "$$MIGRATION_DATABASE_URL" status

db-shell: env ## Open a PostgreSQL shell
	docker compose exec postgres psql -U postgres -d mycloud

redis-shell: env ## Open a Redis CLI session
	@docker compose exec redis sh -c 'redis-cli -a "$$REDIS_PASSWORD"'

rabbitmq-logs: ## Follow RabbitMQ logs
	docker compose logs -f rabbitmq

build-image-import: ## Build the operator image import utility
	mkdir -p bin
	$(GO) build -trimpath -o bin/mycloud-image-import ./cmd/image-import

build-image-distribute: ## Build the mTLS image distribution utility
	mkdir -p bin
	$(GO) build -trimpath -o bin/mycloud-image-distribute ./cmd/image-distribute

clean-dev: ## DANGEROUS: remove containers and ALL local dependency volumes
	@echo "This permanently deletes local PostgreSQL, Redis and RabbitMQ data."
	@read -r -p "Type DELETE to continue: " answer; test "$$answer" = "DELETE"
	docker compose down -v
