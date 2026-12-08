# Machine images

This package owns the organization-scoped machine image catalogue and immutable image-version lifecycle. PostgreSQL stores metadata and SHA-256 digests; QCOW2 bytes live in a local content-addressed file store.

## Responsibilities

- Create and list organization image catalogue entries.
- Register draft versions with format, architecture, minimum disk size, byte size and SHA-256 digest.
- Verify the stored blob before accepting a version and again before publication.
- Permit only `draft -> published -> deprecated` version transitions.
- Append image lifecycle actions to the organization audit stream in the same transaction as metadata changes.
- Enforce tenant access through transaction-scoped RLS and the `images.read` / `images.manage` permissions.

## Deliberate boundaries

QCOW2 files are imported by an operator using `cmd/image-import`; arbitrary filesystem paths are never accepted over the API. Published content-addressed blobs can be copied to a selected compute host through the mTLS host-agent endpoint using `cmd/image-distribute`. The host verifies the byte count, QCOW2 header and SHA-256 digest before atomically installing the digest-named file.

This module does not schedule distribution, reconcile a desired image set across hosts, scan images for malware, verify publisher signatures, or automatically select catalogue versions during VM launch. The provisioning contract still receives a safe image filename.

See [the image catalogue guide](../../../docs/compute/image-catalogue.md) and [image distribution guide](../../../docs/compute/image-distribution.md) for the operator workflows.
