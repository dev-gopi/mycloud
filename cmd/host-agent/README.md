# MyCloud host agent

This command starts the separately deployed Linux host agent. It exposes a narrow HTTPS API protected by required mutual TLS, accepts validated provisioning/deletion jobs, records idempotent operation results in its local journal, and invokes only the configured libvirt operations.

The agent also accepts operator-driven image transfers at `HEAD` and `PUT /v1/images/{sha256}`. It installs digest-addressed QCOW2 objects in `LIBVIRT_IMAGE_DIR` only after validating the size, QCOW2 header and SHA-256 digest. The endpoint does not expose image bytes for download and does not accept arbitrary paths or URLs.

Run it on the hypervisor host as a dedicated unprivileged service identity. The included systemd unit permits writes only to the host-agent state directory, image directory and managed VM-volume directory. Configure the image directory ownership and QEMU group access before starting the service. See [the host-agent guide](../../docs/provisioning/libvirt-host-agent.md) and [image distribution guide](../../docs/compute/image-distribution.md).
