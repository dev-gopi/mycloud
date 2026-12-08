# Machine image catalogue — installation and verification

This update adds organization-owned image metadata and immutable QCOW2 versions. It adds database migration `00022_image_catalogue.sql`.

## Apply the update

Use the overlay on the latest MyCloud checkout:

```bash
cd ~/workspace/mycloud
unzip -o ~/Downloads/mycloud-image-catalogue-overlay.zip -d .
rm -f internal/modules/images/.gitkeep
./scripts/mycloud-dev.sh down
./scripts/mycloud-dev.sh up
```

The supervisor applies pending migrations and reapplies the restricted database ownership/grants. Preserve existing named volumes; do not run `docker compose down -v`.

The ownership script grants `mycloud_owner` execute permission on the transaction-local `app_private.current_organization_id()` helper because the fixed-purpose image RLS predicates run as `mycloud_owner`. The API keeps its existing execute permission for ordinary tenant RLS policies; it still cannot directly execute the low-level `has_organization_permission` helper.

Confirm the database version:

```bash
make migrate-status
```

The latest migration should be `00022_image_catalogue.sql`.

## Import a standalone QCOW2 image

Install the QEMU utilities package so `qemu-img` is available, then build the operator utility:

```bash
make build-image-import
bin/mycloud-image-import --source /path/to/ubuntu-server.qcow2
```

The command validates the copied file with `qemu-img info` and `qemu-img check`, rejects external backing/data-file dependencies, and stores it by SHA-256 digest. It prints:

```json
{"sha256_digest":"...","size_bytes":123456789}
```

The importer and API must use the same `IMAGE_STORE_DIR`. Local development defaults to `.dev/image-store`; non-development environments default to `/var/lib/mycloud/image-store`. For a containerized API, mount durable storage at that path and make it writable by the non-root API user. Run the importer against the same mounted directory/shared filesystem.

## Register and publish

1. Open the MyCloud console and select **Images**.
2. Create an image catalogue entry.
3. Register a version with the digest and byte size printed by the importer, its version tag, architecture and minimum disk size.
4. Publish the version. The API re-hashes the content-addressed blob immediately before publication.
5. Deprecate a published version when it should no longer be selected for future use.

Published and deprecated version content identity and launch metadata cannot be changed. Deprecated versions cannot be republished.

## Verification

Run the normal checks:

```bash
./scripts/project-check.sh
```

Run the database-backed image integration test:

```bash
make test-image-integration
```

This test creates two organizations, checks that one cannot read the other's image, registers and publishes an immutable version, deprecates it, verifies that it cannot be republished, and checks that the API database role cannot directly delete versions or modify their content digest.

## Distribute a published image to a compute host

The repository now includes an operator-driven transfer over the host agent's mTLS endpoint. Build and run `mycloud-image-distribute` after publishing a version in the catalogue. The transfer verifies the source digest, checks whether the host already has the same object, and atomically installs the image by digest in `LIBVIRT_IMAGE_DIR`.

Follow [the image distribution guide](docs/compute/image-distribution.md) for host directory permissions, mTLS requirements, the transfer command and verification. Distribution is an explicit operator action; automatic host-cache reconciliation, automatic image selection during VM launch, signed publisher attestations and malware scanning remain separate work. A checksum confirms content identity, not who published the image or whether it is safe.
