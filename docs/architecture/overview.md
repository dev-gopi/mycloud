# MyCloud architecture overview

## Product scope

The initial product is a single-region, single-availability-zone IaaS control plane. It manages organizations, projects and cloud resources through APIs. Initial compute execution will use KVM/QEMU managed by libvirt on registered Linux hosts.

## Planes

- **Control plane:** customer APIs, identity/authorization, resource catalog, quotas, operation records, placement and reconciliation.
- **Management plane:** host inventory, host health, host-agent identity, hardware capacity telemetry and maintenance. Metering provides the usage event contract and read projections; inventory manages project-scoped resource records and lifecycle journals; provisioning executes durable asynchronous provisioning/deletion jobs via the provider adapter contract; the libvirt provider and mTLS-protected host-agent form the hypervisor execution boundary; and compute management provides organization-owned host registration, credentialed heartbeats, capacity snapshots, durable resource reservations and deterministic placement.
- **Data plane:** customer VM execution, virtual networking and virtual block I/O.

Measured usage is stored independently from the reservation-backed quota admission ledger; reconciliation reports drift and does not silently change allocated quota counters.

A control-plane outage must not automatically stop already-running VMs. New management operations may be unavailable until the control plane recovers.

## Deployment topology

Development: Go API runs on the host; PostgreSQL, Redis and RabbitMQ run in Docker Compose. Keycloak is an optional local profile.

Current architecture: organization-dedicated hosts registered through the API, with each host reporting capacity over HTTPS using a one-time enrollment credential. The provisioning worker can opt into database-backed placement and continues to use mTLS and the constrained host-agent contract. Host fleets are matched by organization and exact region. Operators can distribute published, content-addressed machine images to a selected host over the host agent's mTLS image endpoint. The current scheduler uses sticky reservations and does not automatically migrate or fail over VMs or synchronize a desired image set. Future production work includes host groups/zones, HA control-plane dependencies, automatic image distribution scheduling and cache reconciliation, independent monitoring, scheduling fairness and explicit recovery workflows.

## Resource lifecycle

Customer API requests are validated and authorized. The control plane records desired state and an operation. A transactional outbox publishes work to a durable broker. The provisioning worker claims durable jobs. With dynamic placement enabled, it asks a narrow PostgreSQL function to reserve capacity on a fresh, online host that matches the resource organization and region. Capacity reservation is atomic with host-row locking; retries and deletion remain pinned to the original host. The worker dispatches an idempotent request over mutual TLS to the selected host agent. The agent validates a strict VM specification, records successful job IDs in a local fsync-backed journal, and invokes a fixed set of `virsh` and `qemu-img` operations. The static libvirt endpoint remains a fallback for deleting older resources that have no placement reservation.

## Initial non-goals

- Multi-region placement
- Cross-organization shared compute hosts
- Automatic host failover, live migration or scheduler-driven VM evacuation
- Automatic image distribution scheduling, host cache reconciliation and cloud-init customization
- Public customer onboarding
- Production billing
- Production-grade HA
- Container PaaS or FaaS
- Public S3 endpoint
- Arbitrary host command execution
