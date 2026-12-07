# MyCloud architecture overview

## Product scope

The initial product is a single-region, single-availability-zone IaaS control plane. It manages organizations, projects and cloud resources through APIs. Initial compute execution will use KVM/QEMU managed by libvirt on registered Linux hosts.

## Planes

- **Control plane:** customer APIs, identity/authorization, resource catalog, quotas, operation records, placement and reconciliation.
- **Management plane:** host inventory, host health, host-agent identity, hardware capacity telemetry and maintenance. Phase 1.7 introduces the metering event contract and read projections; Phase 1.8 adds the project-scoped resource inventory and lifecycle journal; Phase 1.9 adds durable asynchronous provisioning/deletion jobs and the provider adapter contract; Phase 2.0 adds the libvirt provider and mTLS-protected host-agent execution boundary; Phase 2.1 adds organization-owned host registration, credentialed heartbeats, capacity snapshots, durable resource reservations and deterministic placement.
- **Data plane:** customer VM execution, virtual networking and virtual block I/O.

Measured usage is stored independently from the reservation-backed quota admission ledger; reconciliation reports drift and does not silently change allocated quota counters.

A control-plane outage must not automatically stop already-running VMs. New management operations may be unavailable until the control plane recovers.

## Deployment topology

Development: Go API runs on the host; PostgreSQL, Redis and RabbitMQ run in Docker Compose. Keycloak is an optional local profile.

Phase 2.1 target: organization-dedicated hosts registered through the API, with each host reporting capacity over HTTPS using a one-time enrollment credential. The provisioning worker can opt into database-backed placement and continues to use mTLS and the constrained host-agent contract. Host fleets are matched by organization and exact region. The current scheduler uses sticky reservations and does not automatically migrate or fail over VMs. Future production work includes host groups/zones, HA control-plane dependencies, image distribution, independent monitoring, scheduling fairness and explicit recovery workflows.

## Resource lifecycle

Customer API requests are validated and authorized. The control plane records desired state and an operation. A transactional outbox publishes work to a durable broker. The Phase 1.9 worker claims durable jobs. With Phase 2.1 dynamic placement enabled, it asks a narrow PostgreSQL function to reserve capacity on a fresh, online host that matches the resource organization and region. Capacity reservation is atomic with host-row locking; retries and deletion remain pinned to the original host. The worker dispatches an idempotent request over mutual TLS to the selected host agent. The agent validates a strict VM specification, records successful job IDs in a local fsync-backed journal, and invokes a fixed set of `virsh` and `qemu-img` operations. The static Phase 2.0 endpoint remains a fallback for deleting older resources that have no placement reservation.

## Initial non-goals

- Multi-region placement
- Cross-organization shared compute hosts
- Automatic host failover, live migration or scheduler-driven VM evacuation
- Host image distribution and cloud-init customization
- Public customer onboarding
- Production billing
- Production-grade HA
- Container PaaS or FaaS
- Public S3 endpoint
- Arbitrary host command execution
