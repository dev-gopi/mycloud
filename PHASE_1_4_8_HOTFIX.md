# MyCloud Phase 1.4.8 integration-test hotfix

This overlay repairs existing integration tests for the Phase 1.4.8 RLS repository API and tenant-context requirements.

## What it fixes

- Updates invitation-token lookup calls to include the authenticated recipient user ID and token digest.
- Creates verified invitee identities whose email matches the invitation under test.
- Updates the invitation expiry call to include an authorized actor and organization.
- Sets transaction-local identity/organization context before API-role organization, membership and IAM fixture writes.
- Seeds cross-tenant fixtures under the matching tenant context.
- Uses the migration-owner cleanup connection for assertions that intentionally inspect rows hidden from an unscoped API connection.
- Performs IAM integration-test state changes in a tenant-scoped API transaction.

## Apply

Extract this ZIP at the repository root (`~/workspace/mycloud`). It replaces six Go integration-test files only. It does not change migrations, `.env`, secrets, database volumes, runtime code or database privileges.

**Migration 00009 has already been applied by the Phase 1.4.8 installer. Do not run the installer or migration again for this test-only hotfix.**

Then run:

```bash
make fmt
make test
make vet
go test -race ./...
make test-integration
make test-rls
```
