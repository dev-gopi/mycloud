# MyCloud Phase 1.4.3 patch notes

## Added
- Atomic invitation acceptance repository workflow.
- Acceptance service and authenticated `POST /api/v1/invitations/accept` handler.
- Verified-email requirement and token one-time consumption.
- Membership creation/reactivation and organization role binding in one transaction.
- PostgreSQL outbox polling worker with leases, stale-event skipping, retry/backoff and dead-letter handling.
- SMTP mailer with STARTTLS enforcement outside development and local Mailpit support.
- Separate `cmd/outbox-worker` binary and `make run-outbox-worker` target.
- Mailpit Compose profile and `make mail-up`, `make mail-down`, `make mail-logs` targets.
- Migration 00005 to allow skipped outbox events.
- Local invitation delivery and acceptance smoke-test flows.

## Security and reliability notes
- Invitation token stays encrypted in the outbox and hashed in the invitation row.
- Token is placed in a URL fragment to avoid sending it in HTTP request URLs and Referer headers.
- Email acceptance requires a verified Keycloak email matching the invitation.
- SMTP credentials require STARTTLS.
- Production SMTP configuration requires STARTTLS; insecure SMTP is development-only.
- The outbox worker currently supports one active encryption key ID. Keep that key available until all queued events encrypted under it are drained.
- Delivery is at-least-once; a duplicate email is possible after an SMTP success followed by a worker/database crash before marking the event delivered.
- The worker polls PostgreSQL directly; RabbitMQ is not used by this worker in this phase.

## Required migration
- `00005_allow_skipped_outbox_events.sql`

## Verification on developer machine
```bash
make tidy
make fmt
make test
make vet
go test -race ./...
make migrate-status
make migrate-up
make test-integration
python3 -m py_compile scripts/invitation-smoke-test.py scripts/invitation-acceptance-smoke-test.py
```
