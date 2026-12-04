# MyCloud Invitation persistence — Invitation persistence and repository

## Scope

This implementation adds the database model and repository primitives for organization invitations. It does not add HTTP endpoints or email delivery yet.

## Data protection

- The application generates a 256-bit cryptographically random URL-safe token.
- The application stores only SHA-256(decoded 32-byte token payload) in `tenancy.invitations.token_hash`.
- The plaintext token is returned once by `GenerateInvitationToken` and must be passed only to a future delivery service. Never log it or persist it.
- Token lookup accepts only the canonical 43-character base64url encoding of 32 random bytes.
- Unknown, accepted, revoked and expired tokens are reported as `ErrNotFound` by the pending-token lookup.

SHA-256 is appropriate here because the input token has 256 bits of cryptographic entropy. This is not a password hash; human-selected passwords must use a dedicated password hashing algorithm.

## Invitation policy

- Invitations are organization-scoped.
- Initial TTL is seven days. A one-minute validation tolerance accounts for application/database timestamp skew; PostgreSQL independently enforces a maximum lifetime of seven days plus that tolerance.
- Email addresses are trimmed and lowercased for matching.
- Only `admin`, `member` and `billing_admin` can be assigned through invitations. The `owner` role cannot be granted through this flow.
- Organization owners may invite admins, members and billing admins.
- Organization admins may invite members and billing admins, but cannot invite another admin.
- Only active organization owners/admins with `organizations.members.manage` may create, list or revoke invitations.
- One pending invitation per organization/email is enforced by a partial unique index.
- Expired pending invitations are transitioned to `expired` before a replacement invitation is inserted.
- Revoking an already revoked/expired invitation is idempotent. Accepted invitations cannot be revoked; membership removal is a separate lifecycle operation.

## Repository primitives

- `GenerateInvitationToken`
- `HashInvitationToken`
- `NormalizeInvitationEmail`
- `Repository.CreateInvitation`
- `Repository.ListInvitations`
- `Repository.GetPendingInvitationByTokenHash`
- `Repository.RevokeInvitation`
- `Repository.ExpirePendingInvitations`

The repository never returns token hashes or plaintext tokens in an `Invitation` model.

## Migration

`00003_create_organization_invitations.sql` creates the invitation table, status/timestamp consistency constraints, token-hash uniqueness, one-pending-invitation uniqueness and indexes for organization listing and expiry sweeps.

Apply:

```bash
make migrate-status
make migrate-up
```

Rollback only in a disposable development database:

```bash
make migrate-down
```

## Verification

```bash
make tidy
make fmt
make test
make vet
go test -race ./...
make migrate-status
```

The Go unit tests cover token generation/validation, email normalization, role-grant policy and request validation.

The optional PostgreSQL integration test exercises create/list/token lookup/duplicate rejection/revocation/idempotent revocation/expiry batching against a disposable migrated database:

```bash
set -a
source ./.env
set +a
MYCLOUD_TEST_DATABASE_URL="$DATABASE_URL" go test ./internal/modules/tenancy -run TestInvitationRepositoryIntegration -v
```

Use a disposable development database. The integration test creates and removes its own fixture organization, user, role binding and invitations.

## Next implementation

Invitation API will add authenticated HTTP handlers and a service layer. The invitation service will generate the raw token, pass only its hash to the repository, and hand the raw token to an email-delivery/outbox boundary. Invitation delivery will implement atomic acceptance after verifying that the authenticated Keycloak user's email is verified and matches the invitation email.
