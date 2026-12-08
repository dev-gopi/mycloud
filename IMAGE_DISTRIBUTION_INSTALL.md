# Image distribution — installation and verification

This update adds operator-driven image transfer from the control-plane content store to one selected compute host. It does not add a database migration.

## Apply the source update

Use the overlay on the current MyCloud checkout, then run the normal project checks:

```bash
cd ~/workspace/mycloud
unzip -o ~/Downloads/mycloud-image-distribution-overlay.zip -d .
./scripts/project-check.sh
```

Build both utilities on a machine with the Go toolchain declared in `go.mod`:

```bash
make build-image-import
make build-image-distribute
make build-host-agent

sudo install -o root -g root -m 0755 dist/mycloud-host-agent /usr/local/bin/mycloud-host-agent
sudo install -o root -g root -m 0644 deploy/systemd/mycloud-host-agent.service /etc/systemd/system/mycloud-host-agent.service
```

## Prepare the host image directory

The included systemd unit uses `ProtectSystem=strict`. Create the image directory before starting the service and install the updated unit so it explicitly permits writes to `/var/lib/mycloud/images`:

```bash
sudo install -d -o root -g root -m 0755 /var/lib/mycloud
sudo install -d -o mycloud-agent -g libvirt-qemu -m 2750 /var/lib/mycloud/images
sudo systemctl daemon-reload
sudo systemctl restart mycloud-host-agent
```

The host-agent service account owns the image directory and writes files with mode `0640`. The QEMU process reads them through the `libvirt-qemu` group. Confirm the service account has `libvirt-qemu` as its primary group, as configured by the included unit. The parent `/var/lib/mycloud` remains root-owned.

Configure these values in the host agent environment file:

```dotenv
LIBVIRT_IMAGE_DIR=/var/lib/mycloud/images
HOST_AGENT_IMAGE_TRANSFER_TIMEOUT=45m
HOST_AGENT_ALLOWED_CLIENT_DNS=mycloud-provisioner.local
```

`HOST_AGENT_ALLOWED_CLIENT_DNS` must include the DNS SAN of the mTLS client certificate used by the distribution command. Keep the list restricted to approved operator/provisioning identities.

## Import and publish an image

Import a standalone QCOW2 image on the control-plane operator machine:

```bash
./bin/mycloud-image-import --source /path/to/approved-image.qcow2
```

Use the returned SHA-256 digest and byte size to register a version in the organization image catalogue. Publish that version before distributing it. The importer validates the copied QCOW2 object and stores it in `IMAGE_STORE_DIR`, which must be the same store used by the API.

## Distribute to one host

Load the same mTLS client CA/certificate/key values used by the provisioning worker:

```bash
set -a
source .env
set +a

./bin/mycloud-image-distribute \
  --digest <64-character-sha256> \
  --agent-url https://compute-host.example.internal:9443 \
  --server-name compute-host.example.internal
```

The command verifies the local object, checks the host's installed digest and size with `HEAD`, and streams the object with `PUT` only when it is missing. The host validates the exact byte count, QCOW2 header and SHA-256 digest, then atomically installs `<digest>.qcow2`. Repeating the command for the same object is idempotent.

The existing VM provisioning contract still accepts an image filename. Use the digest-named filename in the compute specification after confirming the transfer succeeded. Automatic catalogue selection and pre-provision synchronization are not part of this update.

## Verification boundaries

- The transfer endpoint is available only through the host agent's required mTLS client authentication.
- Transfers are limited to 200 GiB and one active image disk operation per host agent.
- The source and host both verify the SHA-256 digest; this proves content identity, not publisher identity or absence of malware.
- The operator command does not query the catalogue database. Distribute only a version that an authorized operator has confirmed is published.
- Automatic host cache reconciliation, signed publisher attestations, malware scanning and automatic VM-launch selection remain separate work.

No database migration or volume reset is required.
