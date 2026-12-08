# Host registration, capacity discovery and placement

## Scope

The compute module provides an organization-owned compute host registry, one-time host enrollment credentials, periodic capacity heartbeats, durable capacity reservations, and worker-side placement for the KVM/libvirt provider.

The first scheduling model is intentionally **organization-dedicated**: a registered host belongs to one organization and is eligible only for resources belonging to that organization and matching its region. Shared multi-tenant hosts, host groups, zones, live migration, automatic image distribution scheduling, host-cache reconciliation, autoscaling and automated failover are not included. Operators can explicitly distribute a published image to a selected host using the mTLS workflow in [image distribution](image-distribution.md).

## Trust boundary

- Organization administrators register hosts using the OIDC-protected control-plane API.
- Registration returns a cryptographically random 256-bit enrollment token exactly once. PostgreSQL stores only its SHA-256 digest.
- The host agent sends its capacity heartbeat to the internal endpoint over HTTPS using the enrollment token as a bearer credential. The control plane never accepts the raw token for any other purpose.
- The provisioning worker calls the host agent over HTTPS/mTLS. The worker does not receive a libvirt socket or shell access.
- The host agent continues to enforce the fixed VM contract and allow-listed libvirt operations.
- Control-plane URLs, agent URLs and TLS trust material must be provisioned by an operator. Keep host-agent endpoints on a private management network and firewall port 9443 to the provisioning-worker nodes.

## Registration API

Register a host:

```http
POST /api/v1/organizations/{organizationID}/compute/hosts
Authorization: Bearer <OIDC access token>
Content-Type: application/json
```

```json
{
  "name": "compute-01",
  "region": "local-1",
  "agent_url": "https://compute-01.internal:9443",
  "server_name": "compute-01.internal"
}
```

The `agent_url` must be an HTTPS origin. `server_name` must be a DNS name present in the host agent's TLS server certificate SAN and is used for hostname verification by the worker. The control plane returns a host object and an `enrollment_token`; store the token securely in the host's root-owned environment file. It cannot be retrieved again from the API or database. If it is lost, disable the old host and register a replacement with a new name; token rotation is a later feature.

Other organization-scoped endpoints:

- `GET /api/v1/organizations/{organizationID}/compute/hosts`
- `GET /api/v1/organizations/{organizationID}/compute/hosts/{hostID}`
- `PATCH /api/v1/organizations/{organizationID}/compute/hosts/{hostID}/status` with `{"status":"draining"}`, `{"status":"disabled"}`, or `{"status":"online"}`.

The internal heartbeat endpoint is:

```http
POST /api/v1/internal/compute/hosts/{hostID}/heartbeat
Authorization: Bearer <host enrollment token>
Content-Type: application/json
```

Host management requires the `compute.hosts.manage` organization permission. Reading hosts requires `compute.hosts.read`. The default organization owner/admin roles receive these permissions.

## Capacity reporting

When reporter configuration is present, the host agent sends a heartbeat immediately at startup and then at `HOST_AGENT_HEARTBEAT_INTERVAL` (default 30 seconds). It reports:

- Logical vCPU count from the Go runtime's host CPU view, less `HOST_AGENT_RESERVED_VCPUS`.
- `MemTotal` and `MemAvailable` from `/proc/meminfo`, with `HOST_AGENT_RESERVED_MEMORY_MIB` subtracted from available memory.
- Total and available blocks for the filesystem containing `LIBVIRT_VOLUME_DIR`, with `HOST_AGENT_RESERVED_DISK_GIB` subtracted from available disk.

These are scheduling capacity figures, not guest-level performance telemetry or billing measurements. Tune the reserved headroom for the host workload. The configured interval must be 10 seconds to 5 minutes. A host is considered stale for list/status projection and placement after 90 seconds without a valid heartbeat.

Example host-agent environment additions:

```dotenv
HOST_AGENT_CONTROL_PLANE_URL=https://api.example.internal
HOST_AGENT_ID=<host UUID from registration>
HOST_AGENT_ENROLLMENT_TOKEN=<one-time registration token>
HOST_AGENT_CONTROL_PLANE_CA_FILE=/etc/mycloud/certs/control-plane-ca.crt
HOST_AGENT_HEARTBEAT_INTERVAL=30s
HOST_AGENT_RESERVED_VCPUS=1
HOST_AGENT_RESERVED_MEMORY_MIB=2048
HOST_AGENT_RESERVED_DISK_GIB=20
```

`HOST_AGENT_CONTROL_PLANE_URL` must be an HTTPS origin reachable from the hypervisor. Set the CA file when the control-plane HTTPS certificate is issued by a private CA; otherwise the host agent uses the system trust store. Keep the enrollment token in a root-owned `0600` systemd EnvironmentFile. The service process does not need to own that file because systemd reads it before dropping privileges.

## Enable dynamic placement

Keep the static endpoint and region configured as a fallback for deletion of resources created before dynamic placement was enabled. The worker config requires the static fallback even when dynamic placement is enabled.

```dotenv
LIBVIRT_AGENT_ENABLED=true
LIBVIRT_DYNAMIC_PLACEMENT_ENABLED=true
LIBVIRT_AGENT_URL=https://legacy-host.internal:9443
LIBVIRT_REGION=local-1
LIBVIRT_CA_FILE=/run/mycloud/libvirt-tls/ca.crt
LIBVIRT_CLIENT_CERT_FILE=/run/mycloud/libvirt-tls/client.crt
LIBVIRT_CLIENT_KEY_FILE=/run/mycloud/libvirt-tls/client.key
LIBVIRT_SERVER_NAME=legacy-host.internal
LIBVIRT_HTTP_TIMEOUT=5m
```

For Docker Compose, retain the read-only `secrets/worker` mount and the non-root worker UID/GID settings. Set `LIBVIRT_DYNAMIC_PLACEMENT_ENABLED=true` in `.env`, then recreate the provisioning worker:

```bash
docker compose config --quiet
docker compose --profile workers up -d --build provisioning-worker
docker compose logs -f provisioning-worker
```

When the flag is false, the worker deliberately hides the optional placement-resolver interface and retains static endpoint behavior. When true, new libvirt provisioning jobs must be assigned a registered eligible host. Existing resources without a compute reservation continue to use the static endpoint for deletion. Keep that fallback until all legacy resources have been deleted or migrated through a separately designed adoption process.

## Placement and capacity reservations

A new `libvirt` `compute.instance` resource must have `quantity: 1`, a `region` matching the registered host region, and this metadata shape:

```json
{
  "compute": {
    "vcpus": 2,
    "memory_mib": 4096,
    "disk_gib": 30,
    "image": "ubuntu-24.04-server.qcow2"
  }
}
```

The image filename must already exist under the host's configured `LIBVIRT_IMAGE_DIR` and pass the host-agent path checks. Operators can distribute a published catalogue version to a selected host before launching a VM; the current provisioning path does not resolve a catalogue version or synchronize the image automatically. See [image distribution](image-distribution.md).

The placement function filters hosts to the same organization and region, `online` status, a heartbeat and capacity snapshot no older than 90 seconds, and sufficient vCPU, memory and disk after subtracting active reservations. It uses deterministic best-fit ordering and locks the candidate host row with `FOR UPDATE ... SKIP LOCKED`, so concurrent workers cannot over-reserve a host. The same resource keeps the same host reservation through retries and deletion. Capacity is released only after a provisioning job is permanently dead-lettered or a delete job succeeds.

Draining and disabled hosts are excluded from new placements. Existing resource reservations remain sticky so retries and deletion return to the original host. The scheduler does not automatically move resources to another host when a host fails: after an ambiguous provider operation, silently selecting a different host could create duplicate VMs. Host loss requires operator investigation and a later explicit recovery workflow.

If no eligible host has capacity, the worker schedules the job for retry using the existing bounded provisioning backoff. Repeated failures eventually reach the existing dead-letter policy.

## Migration and verification

Migration `00016_compute_hosts_capacity_placement.sql` creates the `compute` schema, tenant-scoped host/capacity tables, reservation records, narrow SECURITY DEFINER heartbeat/placement functions and job-finalization cleanup trigger. The worker receives EXECUTE on placement only; it receives no direct read/write access to compute tables or reservations.

Run:

```bash
make migrate-up
./scripts/transfer-db-ownership.sh
make test
make vet
go test -race ./...
make test-compute-integration
make migrate-status
```

The PostgreSQL integration test registers an isolated tenant host, authenticates a heartbeat, verifies a second organization cannot see it, creates two jobs that each need five vCPUs on an eight-vCPU host, resolves them concurrently, and asserts exactly one obtains capacity. It also verifies that retrying the placed resource returns its existing host reservation.

## Operational notes

- A host heartbeat authenticates the host but does not prove the host agent's VM operations are functioning; use systemd/service health and host-agent logs as well.
- Heartbeat enrollment tokens are long-lived until the host is disabled. Protect the host EnvironmentFile and rotate by replacing the host registration if exposed.
- Capacity is an admission-control estimate. Reserve adequate CPU, memory and disk headroom for the host OS, libvirt, image cache and other workloads.
- Host rows are tenant-owned. Capacity reservations are not exposed to either runtime role; only the worker's narrow placement function can create/read them.
- Keep database and API backups before applying migrations. The migration down section removes host registrations and placement records; it is not a reversible migration of provisioned VMs.
