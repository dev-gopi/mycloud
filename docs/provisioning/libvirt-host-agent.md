# Libvirt host-agent integration

## Scope and trust boundary

The initial compute backend is KVM/QEMU managed by libvirt. The provisioning worker does not mount the hypervisor socket and does not execute host commands. It calls one configured host agent over HTTPS with mutual TLS. The host agent accepts only a client certificate signed by the configured CA and containing one of the explicitly allowed DNS SAN values. It exposes only `POST /v1/provision` and `POST /v1/delete`; it has no shell, arbitrary command, or generic libvirt API endpoint.

Static mode supports one explicitly configured region and agent endpoint per provisioning worker. It does not add multi-host placement, host registration/enrollment, VM networking orchestration, cloud-init, snapshots or live migration. Published images can be copied to a selected host through the separate mTLS image-transfer endpoint and operator utility; this does not add automatic distribution scheduling or catalogue selection during VM provisioning. Host-agent CA/certificates are provisioned out-of-band and must be rotated by an operator. See [image distribution](../compute/image-distribution.md).

## Compute metadata contract

A `compute.instance` resource created with `provider: "libvirt"` must contain this object in `metadata`:

```json
{
  "compute": {
    "vcpus": 2,
    "memory_mib": 4096,
    "disk_gib": 30,
    "image": "ubuntu-24.04-server.qcow2",
    "network": "default"
  }
}
```

Each inventory resource provisions exactly one VM (`quantity` must be `1`); multi-instance fan-out is not included. Limits: 1–64 vCPUs, 256–1,048,576 MiB memory, 1–10,000 GiB disk. The image must be a regular `.qcow2` file directly inside `LIBVIRT_IMAGE_DIR`; paths, parent traversal and symlinks escaping the image directory are rejected. The requested network must exactly match the operator-configured `LIBVIRT_NETWORK` and must already be active in libvirt. The agent creates a copy-on-write volume in `LIBVIRT_VOLUME_DIR` and a KVM domain with a deterministic name derived from the resource UUID.

Only the root disk and one libvirt network interface are created. The agent does not inject user-provided XML, shell commands, kernel arguments, arbitrary paths, or arbitrary libvirt flags.

## Install host prerequisites (Ubuntu/Debian)

Install and configure KVM/libvirt on each compute host using the distribution's supported packages. For a development host:

```bash
sudo apt-get update
sudo apt-get install -y qemu-kvm libvirt-daemon-system libvirt-clients qemu-utils
sudo systemctl enable --now libvirtd
virsh -c qemu:///system list --all
virsh -c qemu:///system net-list --all
```

Create a dedicated service identity and directories. The exact libvirt socket and QEMU service groups vary by distribution; inspect them before installing the service. On common Debian/Ubuntu packages, the agent needs access to the libvirt socket and the QEMU process needs group read access to managed volumes:

```bash
getent group libvirt
getent group kvm
getent group libvirt-qemu
sudo useradd --system --home /var/lib/mycloud-host-agent --shell /usr/sbin/nologin mycloud-agent || true
sudo install -d -o mycloud-agent -g mycloud-agent -m 0700 /var/lib/mycloud-host-agent
# QEMU needs group read/write on VM disk files, not write permission on this directory.
sudo install -d -o mycloud-agent -g libvirt-qemu -m 2750 /var/lib/libvirt/images/mycloud
# The control-plane catalogue is not mounted on the host. The operator transfer
# installs published image blobs into this host-local, digest-addressed directory.
sudo install -d -o root -g root -m 0755 /var/lib/mycloud
sudo install -d -o mycloud-agent -g libvirt-qemu -m 2750 /var/lib/mycloud/images
```

The image directory must exist before starting the systemd service because `ProtectSystem=strict` permits writes only to the paths listed in `ReadWritePaths`. The directory is owned by `mycloud-agent:libvirt-qemu` with mode `2750`; the host agent writes image files as `0640`, and QEMU reads them through the `libvirt-qemu` group. The host agent installs only digest-named QCOW2 objects through the mTLS transfer endpoint. Follow [image distribution](../compute/image-distribution.md) to copy a published catalogue version to this directory. The agent does not fetch arbitrary image URLs.

## Build and install the host agent

Build the static Linux binary on a machine with the repository's required Go toolchain:

```bash
make build-host-agent
sudo install -o root -g root -m 0755 dist/mycloud-host-agent /usr/local/bin/mycloud-host-agent
sudo install -d -o root -g libvirt-qemu -m 0750 /etc/mycloud/certs
```

The binary uses `virsh` and `qemu-img` executables configured by absolute path. It must run as a dedicated unprivileged user with only the libvirt socket and managed volume-directory permissions it needs. Do not run the agent as root and do not expose port 9443 to the public internet.

## Development mutual-TLS certificates

The following helper creates a development CA, host-server certificate and worker-client certificate:

```bash
./scripts/generate-dev-host-agent-pki.sh ./secrets
```

It refuses to overwrite existing files. It creates separate `ca/`, `host/`, and `worker/` directories. The CA private key exists only in `ca/`; the host directory contains the server key/certificate and CA certificate; the worker directory contains only the client key/certificate and CA certificate. Mount only `secrets/worker` into the provisioning worker. Keep the CA private key offline after issuing certificates. Never commit `secrets/`, copy private keys into container images, or reuse this development CA in production. Production certificates should be issued by your organization’s PKI and transferred through a secure secret-management process.

For a local same-host development setup, the generated server certificate is valid for `localhost` and `127.0.0.1`, while the worker container reaches the host using `host.docker.internal`. Configure `LIBVIRT_SERVER_NAME=localhost` so certificate verification uses the server certificate's DNS SAN.

## Host-agent environment

Create `/etc/mycloud/host-agent.env` owned by root and mode `0600`. Example:

```dotenv
HOST_AGENT_LISTEN_ADDR=:9443
HOST_AGENT_REGION=local-1
HOST_AGENT_TLS_CERT_FILE=/etc/mycloud/certs/server.crt
HOST_AGENT_TLS_KEY_FILE=/etc/mycloud/certs/server.key
HOST_AGENT_CLIENT_CA_FILE=/etc/mycloud/certs/ca.crt
HOST_AGENT_ALLOWED_CLIENT_DNS=mycloud-provisioner.local
HOST_AGENT_STATE_DIR=/var/lib/mycloud-host-agent
HOST_AGENT_OPERATION_TIMEOUT=5m
HOST_AGENT_IMAGE_TRANSFER_TIMEOUT=45m
HOST_AGENT_MAX_CONCURRENCY=4
LIBVIRT_IMAGE_DIR=/var/lib/mycloud/images
LIBVIRT_VOLUME_DIR=/var/lib/libvirt/images/mycloud
LIBVIRT_NETWORK=default
LIBVIRT_URI=qemu:///system
LIBVIRT_VIRSH_PATH=/usr/bin/virsh
LIBVIRT_QEMU_IMG_PATH=/usr/bin/qemu-img
LIBVIRT_EMULATOR_PATH=/usr/bin/qemu-system-x86_64
```

Install the server certificate/key and CA certificate under `/etc/mycloud/certs`. The generated helper keeps these files under a mode-0700 directory owned by the developer, so copy them with explicit ownership and permissions; do not point the systemd service directly at `./secrets/host`:

```bash
sudo install -o mycloud-agent -g mycloud-agent -m 0600 ./secrets/host/server.key /etc/mycloud/certs/server.key
sudo install -o root -g root -m 0644 ./secrets/host/server.crt /etc/mycloud/certs/server.crt
sudo install -o root -g root -m 0644 ./secrets/host/ca.crt /etc/mycloud/certs/ca.crt
```

The certificate directory is traversable by the service primary group `libvirt-qemu`, while the server private key is readable only by `mycloud-agent`. Keep `/etc/mycloud/host-agent.env` owned by root and mode `0600`.

Install and start the included systemd unit:

```bash
sudo install -m 0644 deploy/systemd/mycloud-host-agent.service /etc/systemd/system/mycloud-host-agent.service
sudo systemctl daemon-reload
sudo systemctl enable --now mycloud-host-agent
sudo systemctl status mycloud-host-agent
```

Review the group names and `ReadWritePaths` in the unit against your distribution before enabling it. The unit deliberately uses filesystem and kernel hardening; adjust only the minimum required permissions if your libvirt package layout differs.

## Configure the provisioning worker

Copy the client certificate, client key and CA certificate into a directory mounted read-only into the provisioning worker. For the local Compose setup, use `./secrets`:

```dotenv
LIBVIRT_AGENT_ENABLED=true
LIBVIRT_AGENT_URL=https://host.docker.internal:9443
LIBVIRT_REGION=local-1
LIBVIRT_TLS_DIR=./secrets/worker
LIBVIRT_WORKER_UID=1000 # replace with: id -u
LIBVIRT_WORKER_GID=1000 # replace with: id -g
LIBVIRT_CA_FILE=./secrets/worker/ca.crt
LIBVIRT_CLIENT_CERT_FILE=./secrets/worker/client.crt
LIBVIRT_CLIENT_KEY_FILE=./secrets/worker/client.key
LIBVIRT_SERVER_NAME=localhost
LIBVIRT_HTTP_TIMEOUT=5m
PROVISIONING_ENABLE_MOCK=false
```

The Compose service remains unprivileged and mounts only `secrets/worker` read-only at `/run/mycloud/libvirt-tls`; it does not mount the host server private key or CA private key. The helper creates the worker directory as mode `0700` and its client key as mode `0600`, owned by the invoking host user. Set `LIBVIRT_WORKER_UID` and `LIBVIRT_WORKER_GID` in the repository `.env` to the output of `id -u` and `id -g` on the Docker host so the process can read the key without making it world-readable. This also works with rootless Docker. Leave the certificate file permissions unchanged. For a production deployment, use a dedicated nonroot worker UID/GID and assign the mounted secret directory to that identity.

For certificate rotation, keep the same owner and restrictive file permissions. Start the worker:

```bash
docker compose config --quiet
docker compose --profile workers up -d --build provisioning-worker
docker compose logs -f provisioning-worker
```

The worker registers the `libvirt` provider only when `LIBVIRT_AGENT_ENABLED=true`. It refuses non-HTTPS URLs, invalid CA/client credentials, unrecognized job regions, and resource types other than `compute.instance`. A worker can still register the development mock provider separately, but never enable it outside development.

## Request and idempotency behavior

The worker sends the durable job UUID as `Idempotency-Key`. The host agent stores successful operations as fsync'd JSON journal files under `HOST_AGENT_STATE_DIR`; repeated delivery of the same job returns the cached result. A job UUID cannot be reused for a different operation/resource. The actual libvirt domain name and volume path are deterministic from the resource UUID, so a retry after a crash between the libvirt side effect and journal write can discover and continue the existing resource.

The journal is local to the host and must be backed up with host state. Do not remove journal files while matching jobs may be retried. Journal retention/compaction and multi-host scheduling are follow-up work. The worker queue remains at-least-once; this is not a claim of distributed exactly-once execution.

## Verification

Unit tests do not require libvirt:

```bash
make test-host-agent
go test -race ./internal/hostagent ./internal/modules/provisioning
```

On a disposable libvirt host with a pre-approved QCOW2 image, set `HOST_AGENT_TEST_IMAGE` and run the opt-in integration test:

```bash
HOST_AGENT_TEST_IMAGE=ubuntu-24.04-server.qcow2 MYCLOUD_LIBVIRT_TEST_ENABLED=true \
  go test -count=1 -v ./internal/hostagent -run '^TestLibvirtProvisionDeleteIntegration$'
```

The integration test creates and then deletes a test domain. Run it only on a development host with an expendable network and base image.

## Security and operational constraints

- mTLS is mandatory; there is no plaintext mode or bearer-token fallback.
- The server verifies the client certificate chain and exact allowed DNS SAN.
- The host agent only accepts the libvirt compute operation contract; it is not an SSH agent or command proxy.
- Resource metadata is strictly decoded, bounded, and converted into a fixed libvirt XML structure.
- Disk/image paths are generated or resolved beneath operator-configured directories.
- No tenant-provided string is passed to a shell; subprocesses use `exec.CommandContext` with explicit arguments.
- Use firewall rules to allow port 9443 only from provisioning-worker nodes. Rotate/revoke client certificates when workers are decommissioned.
- Provider errors are divided into permanent validation/contract errors (HTTP 422) and retryable operation errors (HTTP 503). The existing worker applies bounded backoff and dead-letter policy.

## Host registration and placement

The platform includes an organization-owned host registry and a periodic capacity reporter. The host-agent service can report to the control plane when `HOST_AGENT_CONTROL_PLANE_URL`, `HOST_AGENT_ID`, and `HOST_AGENT_ENROLLMENT_TOKEN` are configured together. The one-time token is issued by the organization host-registration API; the database stores only its SHA-256 digest. See the [host registration and placement guide](../compute/host-registration-and-placement.md) for registration, heartbeat, capacity headroom, dynamic worker configuration, and rollback constraints.

Dynamic placement is opt-in with `LIBVIRT_DYNAMIC_PLACEMENT_ENABLED=true`. Keep the static endpoint, region, CA and worker client certificate configured as a legacy deletion fallback for resources created before placement reservations existed. A host is eligible only when it is online, has a heartbeat and capacity snapshot no older than 90 seconds, belongs to the resource organization, and matches the requested region. Hosts are organization-dedicated; no cross-tenant shared host pool or automatic VM failover is implemented.

