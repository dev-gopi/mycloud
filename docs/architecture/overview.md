# MyCloud architecture overview

## Product scope

The initial product is a single-region, single-availability-zone IaaS control plane. It manages organizations, projects and cloud resources through APIs. Initial compute execution will use KVM/QEMU managed by libvirt on registered Linux hosts.

## Planes

- **Control plane:** customer APIs, identity/authorization, resource catalog, quotas, operation records, placement and reconciliation.
- **Management plane:** host inventory, host health, host-agent identity, hardware telemetry and maintenance. Phase 1.7 introduces the metering event contract and read projections; Phase 1.8 adds the project-scoped resource inventory and lifecycle journal; Phase 1.9 adds durable asynchronous provisioning/deletion jobs and the provider adapter contract. Host-agent credential enrollment and production provider implementations remain future work.
- **Data plane:** customer VM execution, virtual networking and virtual block I/O.

Measured usage is stored independently from the reservation-backed quota admission ledger; reconciliation reports drift and does not silently change allocated quota counters.

A control-plane outage must not automatically stop already-running VMs. New management operations may be unavailable until the control plane recovers.

## Deployment topology

Development: Go API runs on the host; PostgreSQL, Redis and RabbitMQ run in Docker Compose. Keycloak is an optional local profile.

Future production: multiple stateless API replicas, durable queueing, HA PostgreSQL, multiple workers, scheduler leadership/coordination, mTLS host agents, redundant network fabric, replicated storage and independent monitoring.

## Resource lifecycle

Customer API requests are validated and authorized. The control plane records desired state and an operation. A transactional outbox publishes work to a durable broker. Workers schedule and dispatch idempotent commands to an authenticated host agent. The agent interacts with a narrow libvirt adapter. Observed state is reported back and reconciled with desired state.

## Initial non-goals

- Multi-region placement
- Public customer onboarding
- Production billing
- Production-grade HA
- Container PaaS or FaaS
- Public S3 endpoint
- Arbitrary host command execution
