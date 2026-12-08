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

The first release accepts QCOW2 files imported by an operator using `cmd/image-import`. It does not accept arbitrary filesystem paths over the API, distribute images to compute hosts, scan images for malware, or create virtual machines. Compute hosts still use their configured local image directory.

See [the image catalogue guide](../../../docs/compute/image-catalogue.md) for the import, registration and publication workflow.
