# Invitation delivery — Invitation acceptance and email delivery

## Scope

This implementation completes the initial organization invitation lifecycle:

1. An authenticated owner/admin creates an invitation (Invitation API).
2. The API and invitation record plus encrypted delivery event commit atomically.
3. The PostgreSQL outbox worker claims the delivery event and checks that the invitation is still pending, unexpired, and belongs to an active organization.
4. The worker decrypts the one-time token in memory and sends an email through SMTP.
5. The invitee signs in with Keycloak and posts the token to `POST /api/v1/invitations/accept`.
6. The API requires a verified email matching the invited address. The repository consumes the token, creates/reactivates the organization membership, and assigns the invitation role in one database transaction.

The plaintext token is never stored in the invitations table or returned by invitation creation/list APIs. The outbox stores only AES-256-GCM ciphertext; the invitation table stores only the SHA-256 token hash.

## Acceptance API

`POST /api/v1/invitations/accept`

Authenticated with a Keycloak access token whose local MyCloud identity has `email_verified=true`.

Request:

```json
{
  "token": "<one-time-invitation-token>"
}
```

Success: HTTP 200 with invitation ID, organization ID/name, email, role, membership status, and accepted timestamp. The token and token hash are not returned.

Unknown, revoked, accepted, or expired tokens produce the same not-found behavior. An unverified account or email mismatch is rejected. The invitation token is one-use.

If a previously removed user accepts a new invitation, the organization membership is reactivated, but old project memberships and role bindings are removed so prior project privileges are not silently restored. Existing active, suspended, or pending membership is not silently modified.

## Email-delivery worker

The worker is a separate process:

```bash
make run-outbox-worker
```

It polls PostgreSQL's `platform.outbox_events` table directly. RabbitMQ is not used by this worker in this implementation; RabbitMQ remains available for later asynchronous platform workloads.

The worker uses row claiming with `FOR UPDATE SKIP LOCKED`, a time-bounded lease, a unique worker ID, exponential retry delay, and dead-letter status after the configured maximum attempts. It checks the invitation's current token hash and active organization status before sending. Events for revoked, accepted, expired, resent/superseded, or suspended-organization invitations are marked `skipped`, and the encrypted secret is cleared.

Delivery is **at least once**, not exactly once. If SMTP accepts a message and the worker process crashes before recording `delivered`, the event can be sent again after its lease expires. A stable Message-ID is used to help downstream mail systems identify duplicates, but duplicate delivery remains possible.

The worker currently supports one active invitation-encryption key ID. A key-ID mismatch is retried without immediately clearing ciphertext, but the row can still reach its configured maximum attempts and become dead. Do not rotate `INVITATION_ENCRYPTION_KEY` or its ID while encrypted pending/retryable outbox events still depend on the old key. A future keyring/KMS integration will support controlled rotation.

## Local email testing with Mailpit

Mailpit captures mail locally; it does not send it to the public internet.

1. For a browser end-to-end test, create a pending invitation from the MyCloud Console and let the invitee self-register or sign in using the invited email. The smoke-test helper below remains useful when exercising the API independently.
2. Verify the Keycloak `mycloud-web` client still allows the local callback URI `http://127.0.0.1:8765/callback` and Web Origin `http://127.0.0.1:8765` configured for the earlier OIDC smoke test.
3. Start the API and create a pending invitation without revoking it:

   ```bash
   MYCLOUD_INVITEE_EMAIL=invitee@example.test \
     python3 scripts/invitation-smoke-test.py --leave-pending
   ```

4. Start Mailpit:

   ```bash
   make mail-up
   ```

   Open <http://127.0.0.1:8025>.

5. Start the worker in another terminal:

   ```bash
   make run-outbox-worker
   ```

6. Open the invitation email in Mailpit. The token is placed in the URL fragment (`#token=...`), not the query string. Copy only the token value after `#token=`. URL fragments are not sent to the web server in HTTP requests or `Referer` headers. The embedded MyCloud Console now reads the fragment, removes it from browser history, preserves the token only in the current browser tab across sign-in, and POSTs it in the authenticated request body after the invitee signs in.
7. Run the local acceptance helper. It prompts for the token without echoing it, then launches a fresh Keycloak login (`prompt=login`) so the invitee can sign in with the matching verified email:

   ```bash
   MYCLOUD_INVITEE_EMAIL=invitee@example.test \
     python3 scripts/invitation-acceptance-smoke-test.py
   ```

The helper never prints the invitation token, authorization code, or access token.

## Environment variables

Local development defaults:

- `PUBLIC_APP_URL=http://127.0.0.1:8080`
- `SMTP_ADDR=127.0.0.1:1025`
- `SMTP_FROM=no-reply@mycloud.local`
- `SMTP_ALLOW_INSECURE=true`
- `SMTP_REQUIRE_STARTTLS=false`
- `OUTBOX_BATCH_SIZE=10`
- `OUTBOX_POLL_INTERVAL=2s`
- `OUTBOX_LEASE_DURATION=2m`
- `SMTP_TIMEOUT=10s`

The runtime config rejects invalid batch sizes, timeouts, poll intervals, retry ranges, and a lease shorter than `batch_size * smtp_timeout + 15s`.

Outside development, SMTP STARTTLS is mandatory, insecure SMTP is forbidden, and `PUBLIC_APP_URL` must use HTTPS. SMTP credentials are rejected unless STARTTLS is required.

## Database migration

`00005_allow_skipped_outbox_events.sql` adds the `skipped` terminal state required when an invitation delivery event is no longer current. Apply it with:

```bash
make migrate-status
make migrate-up
```

## Useful verification queries

```sql
SELECT id, email, status, expires_at, accepted_at
FROM tenancy.invitations
ORDER BY created_at DESC;

SELECT event_type, aggregate_id, status, attempt_count,
       secret_key_id, octet_length(secret_ciphertext) AS encrypted_bytes,
       last_error
FROM platform.outbox_events
WHERE aggregate_type = 'organization_invitation'
ORDER BY created_at DESC;

SELECT o.name, u.email, m.status, r.role_key
FROM tenancy.organization_memberships m
JOIN tenancy.organizations o ON o.id = m.organization_id
JOIN identity.users u ON u.id = m.user_id
LEFT JOIN iam.role_bindings rb
  ON rb.organization_id = m.organization_id
 AND rb.user_id = m.user_id
 AND rb.scope_type = 'organization'
LEFT JOIN iam.roles r ON r.id = rb.role_id
ORDER BY m.created_at DESC;
```

Do not select or print `secret_ciphertext`, invitation tokens, access tokens, or encryption keys in shared logs or support output.

## Out of scope

- Production deployment of the browser acceptance console; the embedded console is for local development and must undergo a production security and deployment review.
- Production email provider deliverability, SPF/DKIM/DMARC and bounce processing.
- Multi-key encryption keyring/KMS rotation.
- Exactly-once SMTP delivery (SMTP cannot provide it with this database pattern).
- Publishing the outbox into RabbitMQ; the current worker polls PostgreSQL directly.
