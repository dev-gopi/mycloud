# MyCloud Invitation API — Invitation service and REST API

## Scope

This implementation exposes organization invitation management through authenticated APIs. It adds a service layer, PostgreSQL-backed rate limiting, AES-256-GCM protection for delivery tokens, and a transactional outbox. It does **not** send email; an outbox delivery worker and email provider adapter are a later implementation.

## Endpoints

All endpoints require a valid Keycloak access token.

| Method | Endpoint | Behavior |
|---|---|---|
| `POST` | `/api/v1/organizations/{organizationID}/invitations` | Create an organization invitation |
| `GET` | `/api/v1/organizations/{organizationID}/invitations` | List invitations (owner/admin only) |
| `DELETE` | `/api/v1/organizations/{organizationID}/invitations/{invitationID}` | Revoke a pending invitation |
| `POST` | `/api/v1/organizations/{organizationID}/invitations/{invitationID}/resend` | Rotate pending invitation token and queue a new delivery event |

Create request:

```json
{
  "email": "new.member@example.com",
  "role_key": "member"
}
```

Create/resend response:

```json
{
  "invitation": {
    "id": "...",
    "organization_id": "...",
    "email": "new.member@example.com",
    "role_key": "member",
    "status": "pending",
    "invited_by_user_id": "...",
    "expires_at": "...",
    "created_at": "..."
  },
  "delivery_status": "queued"
}
```

The API never returns plaintext invitation tokens, token hashes, or encrypted token material. `queued` means an outbox event has been committed; it does not mean an email has been sent.

## Authorization and role grants

The repository rechecks organization membership and `organizations.members.manage` permission under database row locks. The actor's current role is checked when creating or resending:

- Owner may invite `admin`, `member`, or `billing_admin`.
- Admin may invite `member` or `billing_admin`.
- No invitation can grant `owner`.
- An already-active or suspended member cannot be invited again.

Resend rechecks authorization in the transaction that rotates the token. It only works for a currently pending, unexpired invitation. Revoking an accepted invitation is a conflict; membership removal is a separate workflow.

## Token handling

- Generate 32 random bytes with `crypto/rand`; encode as canonical base64url.
- Persist SHA-256(decoded token bytes) in `tenancy.invitations.token_hash`.
- Encrypt the plaintext token with AES-256-GCM before placing it in the outbox.
- Store nonce || ciphertext || authentication tag in `platform.outbox_events.secret_ciphertext`.
- Store the encryption key ID in `secret_key_id`.
- Use associated data: `mycloud:organization-invitation:v1:{organizationID}:{normalizedEmail}:{roleKey}`.
- Never log the token, ciphertext, access token, or encryption key.

The active encryption key is provided through `INVITATION_ENCRYPTION_KEY`, standard base64 encoding of exactly 32 random bytes. `INVITATION_ENCRYPTION_KEY_ID` identifies the key version. Keep the key outside PostgreSQL and source control. Back it up securely. Do not rotate or replace it while pending outbox events depend on it; implement a key ring/KMS-backed decrypt path before production key rotation.

For production, use a managed KMS or secrets manager and envelope encryption/key versioning rather than a static `.env` secret.

## Transactional outbox

Migration `00004_create_outbox_and_rate_limits.sql` creates `platform.outbox_events` and `platform.rate_limit_buckets`.

Invitation create/resend changes and the encrypted outbox event are committed in the same PostgreSQL transaction. If event insertion fails, the invitation operation rolls back. Outbox payload contains non-secret delivery metadata (`invitation_id`, `organization_id`, recipient email, role and expiry); the token is stored separately as authenticated ciphertext.

Event types:

- `organization.invitation.created`
- `organization.invitation.resent`

The outbox table includes status, attempt count, availability, lease and error fields for a future worker. No publisher/email worker is included in this implementation.

## Rate limits

PostgreSQL provides shared fixed-window counters across API replicas. Initial limits per authenticated actor/action:

- Create: 5 per minute.
- List: 60 per minute.
- Revoke: 10 per minute.
- Resend: 3 per minute.

Exceeded requests return HTTP `429` with a `Retry-After` header. This is an application-level safety control; add edge/API-gateway limits and abuse monitoring before public production exposure.

## Configuration

Add a unique local encryption key without overwriting `.env`:

```bash
if ! grep -q '^INVITATION_ENCRYPTION_KEY=' .env; then
  printf '\nINVITATION_ENCRYPTION_KEY=%s\nINVITATION_ENCRYPTION_KEY_ID=local-v1\n' "$(openssl rand -base64 32 | tr -d '\\n')" >> .env
fi
chmod 600 .env
```

`config.Load` validates that the decoded key is exactly 32 bytes. The API will fail fast if the key is missing or malformed.

## Apply and verify

```bash
make tidy
make fmt
make test
make vet
go test -race ./...
make migrate-status
make migrate-up
make migrate-status
```

Then restart the API:

```bash
make run-api
```

Invitation endpoints require both migration 00003 and migration 00004.

## Manual API verification

Use the existing PKCE smoke-test flow or a browser OAuth client to obtain an access token. Do not put access tokens in shell history or paste them into chat. Example requests (replace placeholders locally):

```bash
curl -i -X POST \
  'http://127.0.0.1:8082/api/v1/organizations/ORG_UUID/invitations' \
  -H "Authorization: Bearer $ACCESS_TOKEN" \
  -H 'Content-Type: application/json' \
  --data '{"email":"new.member@example.com","role_key":"member"}'

curl -i \
  'http://127.0.0.1:8082/api/v1/organizations/ORG_UUID/invitations?page_size=20' \
  -H "Authorization: Bearer $ACCESS_TOKEN"

curl -i -X DELETE \
  'http://127.0.0.1:8082/api/v1/organizations/ORG_UUID/invitations/INVITATION_UUID' \
  -H "Authorization: Bearer $ACCESS_TOKEN"

curl -i -X POST \
  'http://127.0.0.1:8082/api/v1/organizations/ORG_UUID/invitations/INVITATION_UUID/resend' \
  -H "Authorization: Bearer $ACCESS_TOKEN"
```

## Operational queries

```sql
SELECT event_type, status, attempt_count, available_at, created_at
FROM platform.outbox_events
WHERE aggregate_type = 'organization_invitation'
ORDER BY created_at DESC;

SELECT payload, secret_key_id, octet_length(secret_ciphertext) AS encrypted_secret_bytes
FROM platform.outbox_events
WHERE aggregate_type = 'organization_invitation'
ORDER BY created_at DESC;
```

Do not select or print `secret_ciphertext` in routine logs or support output.
