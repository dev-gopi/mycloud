SHELL := /usr/bin/env bash
.DEFAULT_GOAL := help

-include .env
export

GO ?= go
GOOSE_VERSION := v3.30.0
MIGRATIONS_DIR := migrations

.PHONY: help check-tools env infra-up infra-down infra-logs infra-ps identity-up identity-down \
        run-api test race vet fmt tidy migrate-up migrate-down migrate-status db-shell \
        redis-shell rabbitmq-logs clean-dev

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

identity-down: ## Stop local Keycloak
	docker compose stop keycloak

run-api: env ## Run the Go API locally
	@set -a; source ./.env; set +a; $(GO) run ./cmd/api

test: ## Run unit tests
	$(GO) test ./...

race: ## Run tests with the race detector
	$(GO) test -race ./...

vet: ## Run go vet
	$(GO) vet ./...

fmt: ## Format Go source
	gofmt -w $$(find cmd internal -name '*.go' -type f)

tidy: ## Resolve and tidy Go dependencies
	$(GO) mod tidy

migrate-up: env ## Apply database migrations
	@set -a; source ./.env; set +a; $(GO) run github.com/pressly/goose/v3/cmd/goose@$(GOOSE_VERSION) -dir $(MIGRATIONS_DIR) postgres "$$DATABASE_URL" up

migrate-down: env ## Roll back the most recent migration
	@set -a; source ./.env; set +a; $(GO) run github.com/pressly/goose/v3/cmd/goose@$(GOOSE_VERSION) -dir $(MIGRATIONS_DIR) postgres "$$DATABASE_URL" down

migrate-status: env ## Show migration status
	@set -a; source ./.env; set +a; $(GO) run github.com/pressly/goose/v3/cmd/goose@$(GOOSE_VERSION) -dir $(MIGRATIONS_DIR) postgres "$$DATABASE_URL" status

db-shell: env ## Open a PostgreSQL shell
	docker compose exec postgres psql -U postgres -d mycloud

redis-shell: env ## Open a Redis CLI session
	@docker compose exec redis sh -c 'redis-cli -a "$$REDIS_PASSWORD"'

rabbitmq-logs: ## Follow RabbitMQ logs
	docker compose logs -f rabbitmq

clean-dev: ## DANGEROUS: remove containers and ALL local dependency volumes
	@echo "This permanently deletes local PostgreSQL, Redis and RabbitMQ data."
	@read -r -p "Type DELETE to continue: " answer; test "$$answer" = "DELETE"
	docker compose down -v
