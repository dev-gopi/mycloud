# Machine image catalogue

MyCloud stores organization-owned image metadata in PostgreSQL and QCOW2 bytes in a local content-addressed directory. Each image can have multiple immutable versions. The version identifier, architecture, disk requirement, byte size and SHA-256 digest cannot be changed after registration.

## Requirements

- Go 1.27.4 and the MyCloud environment configured.
- `qemu-img` from the QEMU utilities package for format inspection and consistency checks during import.
- A filesystem with enough free space for the imported QCOW2 files. The local default is `.dev/image-store`; production defaults to `/var/lib/mycloud/image-store`. Set `IMAGE_STORE_DIR` to choose another directory.

The API process and the `image-import` command must use the same image store path and have the required filesystem permissions. For a containerized API, mount a durable volume at `/var/lib/mycloud/image-store` and run the importer against that same mounted directory or a shared filesystem. Keep this directory in backup/restore planning.

## Import a QCOW2 file

Run the importer on a trusted operator machine with access to the configured image store:

```bash
go run ./cmd/image-import --source /path/to/ubuntu-server.qcow2
```

The command copies the source into a private temporary file, then checks those exact copied bytes with `qemu-img`. It rejects backing-file and external-data-file dependencies and runs the read-only consistency check before atomically installing the content-addressed object. This avoids validating a source path and then accidentally storing different bytes. It prints JSON containing `sha256_digest` and `size_bytes`. The source file is not modified. Re-importing identical content is idempotent.

You can provide an explicit store directory with `--store-dir`; it must match `IMAGE_STORE_DIR` used by the API.

## Register and publish a version

1. In the console, open **Images** and create an organization image with a unique slug.
2. Choose **Register version** and enter the importer digest and byte size, version tag, architecture and minimum disk size.
3. The API verifies that the content-addressed blob exists and that its byte size and SHA-256 digest match. The version is stored as `draft`.
4. Publish the draft. The API reads and hashes the stored blob again before changing the status to `published`.
5. Deprecate a published version when it should no longer be selected for future use. Existing resources are not changed.

Version state transitions are one-way: `draft -> published -> deprecated`. A published or deprecated version's content digest and launch metadata cannot be edited. A deprecated version cannot be republished.

## API permissions

- `images.read`: list images and inspect versions.
- `images.manage`: create catalogue entries, register versions, publish and deprecate versions.

The catalogue is organization-scoped. PostgreSQL RLS and the `mycloud_app` grants prevent cross-organization access and direct deletion of catalogue records. Image metadata changes append immutable actions to the organization audit stream.

## Current limitations

The catalogue stores one copy in the control-plane local image store. Operators can distribute a published blob to a host through the mTLS host-agent image endpoint and the `mycloud-image-distribute` utility; see [image distribution](image-distribution.md). Automatic distribution scheduling, host cache reconciliation, signed publisher attestations, malware scanning and automatic catalogue selection during VM launch are not implemented yet. Do not treat an image as production-trusted solely because it has a matching checksum; the checksum proves content identity, not publisher identity or absence of malware.

