# Distributing machine images to compute hosts

The image catalogue keeps validated QCOW2 bytes in the control-plane content-addressed image store. A published version can be copied to a compute host through the host agent's authenticated mTLS endpoint.

This release provides an explicit operator-driven transfer. It does not yet schedule distribution jobs, maintain a desired-image set per host, or automatically transfer an image during VM provisioning.

## Security and transfer behavior

- The host-agent endpoint is protected by the host agent's required and verified client certificate. The certificate DNS SAN must be listed in `HOST_AGENT_ALLOWED_CLIENT_DNS`.
- The distribution command uses the existing provisioning client certificate and CA settings (`LIBVIRT_CA_FILE`, `LIBVIRT_CLIENT_CERT_FILE`, and `LIBVIRT_CLIENT_KEY_FILE`) unless flags override them.
- The source is opened from the content-addressed image store and its SHA-256 digest is verified on the same open file before streaming.
- The host accepts only `PUT /v1/images/{sha256}` with a fixed `Content-Length`, `application/octet-stream`, a QCOW2 header and a matching SHA-256 digest.
- The host writes to a private temporary file and atomically renames it to `<digest>.qcow2`. Repeated transfers of the same valid object are idempotent.
- The host exposes only `HEAD` metadata for installed objects. It does not expose image bytes for download.
- Transfers are limited to 200 GiB and the configured `HOST_AGENT_IMAGE_TRANSFER_TIMEOUT` (default 45 minutes, maximum 4 hours). At most one image upload runs at a time on each host agent.
- The host verifies content identity. This is not a publisher signature or malware scan. Only distribute versions that have passed the organization's image publication process.

## Prepare the source image

Import and validate the source QCOW2 on the control-plane operator machine:

```bash
go run ./cmd/image-import --source /path/to/ubuntu-server.qcow2
```

The command prints `sha256_digest` and `size_bytes`. Register the digest and byte size as a draft version in the organization image catalogue, then publish the version. The image store used by `image-import` must be the same `IMAGE_STORE_DIR` used by the API.

## Configure the compute host

On each Linux compute host, configure the existing host-agent mTLS files and set:

```dotenv
LIBVIRT_IMAGE_DIR=/var/lib/mycloud/images
HOST_AGENT_IMAGE_TRANSFER_TIMEOUT=45m
```

Create the image directory before starting the systemd service; the hardened unit allows writes to this exact directory through `ReadWritePaths`. For the included unit, use `mycloud-agent:libvirt-qemu` ownership and mode `2750`. The service account owns the directory and can write image objects; QEMU receives read access through the `libvirt-qemu` group. Files are installed with mode `0640`. The parent `/var/lib/mycloud` can remain root-owned and read-only to the service.

```bash
sudo install -d -o root -g root -m 0755 /var/lib/mycloud
sudo install -d -o mycloud-agent -g libvirt-qemu -m 2750 /var/lib/mycloud/images
```

The host's `HOST_AGENT_ALLOWED_CLIENT_DNS` must include the DNS SAN on the client certificate used by the operator command. Do not widen this list to arbitrary names.

## Distribute a published version

Build the operator utility:

```bash
make build-image-distribute
```

Load the same `.env` used by the provisioning worker and send the published digest to one registered host-agent endpoint:

```bash
set -a
source .env
set +a

./bin/mycloud-image-distribute \
  --digest <64-character-sha256> \
  --agent-url https://compute-host.example.internal:9443 \
  --server-name compute-host.example.internal
```

The command first sends a `HEAD` request. If the host already has a matching digest and size, it skips the upload. Otherwise it streams the verified file using mTLS and validates the host's response.

The image is installed at:

```text
$LIBVIRT_IMAGE_DIR/<sha256>.qcow2
```

For the existing compute job contract, use the digest-based filename as the `compute.image` value when launching a VM:

```json
{
  "compute": {
    "vcpus": 2,
    "memory_mib": 2048,
    "disk_gib": 20,
    "image": "<sha256>.qcow2",
    "network": "default"
  }
}
```

The catalogue-to-VM launch selector and automatic pre-provision image synchronization are separate follow-up work; the current launch path still accepts a safe image filename.

## Verify an installed image

The distribution utility reports the digest and size returned by the host. Operators can also inspect the object through the mTLS-only host-agent endpoint:

```bash
curl --cert "$LIBVIRT_CLIENT_CERT_FILE" \
  --key "$LIBVIRT_CLIENT_KEY_FILE" \
  --cacert "$LIBVIRT_CA_FILE" \
  --head "https://compute-host.example.internal:9443/v1/images/<64-character-sha256>"
```

A matching image returns HTTP 200, `Content-Length`, and an ETag containing the digest. A missing image returns HTTP 404.
