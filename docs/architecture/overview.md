# MyCloud architecture overview

## Product scope

The initial product is a single-region, single-availability-zone IaaS control plane. It manages organizations, projects and cloud resources through APIs. Initial compute execution will use KVM/QEMU managed by libvirt on registered Linux hosts.

## Planes

- **Control plane:** customer APIs, identity/authorization, resource catalog, quotas, operation records, placement and reconciliation.
- **Management plane:** host inventory, host health, host-agent identity, hardware telemetry and maintenance. Phase 1.7 introduces the metering event contract and read projections; Phase 1.8 adds the project-scoped resource inventory and lifecycle journal; Phase 1.9 adds durable asynchronous provisioning/deletion jobs and the provider adapter contract; Phase 2.0 adds a single-region libvirt provider adapter and an mTLS-protected host-agent execution boundary. Dynamic host enrollment, host registry/placement, and multi-host scheduling remain future work.
- **Data plane:** customer VM execution, virtual networking and virtual block I/O.

Measured usage is stored independently from the reservation-backed quota admission ledger; reconciliation reports drift and does not silently change allocated quota counters.

A control-plane outage must not automatically stop already-running VMs. New management operations may be unavailable until the control plane recovers.

## Deployment topology

Development: Go API runs on the host; PostgreSQL, Redis and RabbitMQ run in Docker Compose. Keycloak is an optional local profile.

Current Phase 2.0 target: one configured region and one manually configured agent endpoint per worker deployment, with mTLS and allow-listed libvirt operations. Future production: multiple stateless API replicas, durable queueing, HA PostgreSQL, host registry/enrollment, scheduler leadership/coordination, redundant network fabric, replicated storage and independent monitoring.

## Resource lifecycle

Customer API requests are validated and authorized. The control plane records desired state and an operation. A transactional outbox publishes work to a durable broker. The Phase 1.9 worker claims durable jobs and, for the `libvirt` provider, dispatches an idempotent request over mutual TLS to the manually configured region host agent. The agent validates a strict VM specification, records successful job IDs in a local fsync-backed journal, and invokes a fixed set of `virsh` and `qemu-img` operations. Observed-state reporting, automatic placement, and reconciliation against registered host inventory are planned follow-up work.

## Initial non-goals

- Multi-region placement
- Public customer onboarding
- Production billing
- Production-grade HA
- Container PaaS or FaaS
- Public S3 endpoint
- Arbitrary host command execution
