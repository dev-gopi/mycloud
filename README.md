# MyCloud

MyCloud is an educational, cloud-management platform project. The first release targets a **single-region, single-AZ IaaS control plane** backed by KVM/libvirt. The control plane is a Go modular monolith; long-running work will move to workers, and host-level actions will be performed by a separately secured host agent.

> This repository is a development foundation, not a production-ready cloud service. Do not expose it to untrusted users or the public internet. Production requires the later security, HA, backup, recovery, threat-modeling and operational phases documented below.

## Initial stack

- Go 1.27.4 toolchain
- Chi HTTP router
- pgx + PostgreSQL 18.7
- Redis 8.10.3
- RabbitMQ 4.2.9
- Keycloak 26.8.2 (optional local development profile)
- Goose SQL migrations
- Docker Compose for local dependencies

Versions are pinned to tested release lines, not floating `latest` tags. Review vendor security advisories and update pinned patches regularly.

## Prerequisites

- Linux development machine (Ubuntu 24.04 LTS recommended)
- Go 1.27.4
- Docker Engine and Docker Compose plugin
- Git, Make, OpenSSL

Install Docker using the official instructions: https://docs.docker.com/engine/install/ubuntu/
Install Go using: https://go.dev/doc/install

## Quick start

```bash
# 1. Clone your repository (after creating it) or extract this starter kit.
cd mycloud

# 2. Create local-only credentials. This does not overwrite an existing .env.
./scripts/bootstrap-env.sh

# 3. Verify tooling and syntax.
make check-tools
docker compose config --quiet

# 4. Start local dependencies.
make infra-up

# 5. Download Go modules and create go.sum.
make tidy

# 6. Apply database migrations.
make migrate-up

# 7. Run checks.
make test
make vet

# 8. Start the API in a terminal.
make run-api
```

In another terminal:

```bash
curl -i http://127.0.0.1:8080/healthz
curl -i http://127.0.0.1:8080/readyz
curl -i http://127.0.0.1:8080/api/v1
```

Expected endpoints:

- `GET /healthz` — process liveness; does not depend on PostgreSQL.
- `GET /readyz` — readiness; checks PostgreSQL connectivity.
- `GET /api/v1` — API metadata.

## Optional local identity provider

```bash
make identity-up
```

Open http://127.0.0.1:18081 and sign in with the bootstrap credentials stored in `.env`.

Keycloak's `start-dev` mode is for local development only. It must not be used as the production deployment mode. A production deployment needs optimized Keycloak configuration, HTTPS, trusted hostname configuration, secret management and a properly secured database.

## Useful commands

```bash
make help
make infra-ps
make infra-logs
make migrate-status
make race
make clean-dev  # destructive: removes local volumes after confirmation
```

## Repository layout

```text
cmd/api/                 API process entry point
internal/app/api/        HTTP server and router
internal/platform/       config, logging and database primitives
internal/modules/        future cloud domains (compute, IAM, network, etc.)
deploy/postgres/init/     first-boot local DB initialization
migrations/              versioned PostgreSQL migrations
configs/                 service configuration examples
api/openapi/             public API contract
api/proto/               internal gRPC contracts
docs/architecture/       architecture overview
docs/decisions/          architecture decision records
scripts/                 local developer scripts
tests/                   integration/e2e test areas
```

## Architectural rules

1. PostgreSQL is the source of truth for resource intent and control-plane metadata.
2. Do not execute slow infrastructure operations in HTTP request handlers.
3. Use an operation record + transactional outbox before publishing jobs.
4. Workers and consumers must be idempotent; message delivery can be duplicated.
5. Every customer-owned resource must carry explicit organization/project ownership.
6. Tenant context must be derived from authenticated server-side identity, never trusted from a caller-supplied tenant header.
7. The API must never expose libvirt sockets, host root access or arbitrary host commands.
8. The host agent will be introduced with mutual TLS, host identity, command allow-lists and narrow privilege boundaries.
9. Existing workloads must not depend on the API remaining continuously available.
10. Development Compose defaults bind service ports to loopback only.

## Current scope

Phase 0 foundation only. Compute, tenant IAM, provisioning workers, scheduler, host agent, OVN and Ceph are intentionally not implemented yet. They will be added in dependency order with tests and architecture decisions.
