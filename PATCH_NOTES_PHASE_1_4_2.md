# Phase 1.4.2 patch notes

## Added

- Authenticated invitation create/list/revoke/resend REST endpoints.
- Invitation application-service abstraction.
- Owner/admin role-grant checks remain enforced inside repository transactions.
- AES-256-GCM encryption for delivery tokens with associated data.
- Transactional outbox records for invitation create and resend; encrypted token stored separately from JSON metadata.
- PostgreSQL-backed fixed-window per-actor invitation rate limits shared across API replicas.
- `Retry-After` and HTTP 429 handling.
- Migration 00004 for the outbox and rate-limit bucket tables.
- Configuration for a 32-byte base64-encoded invitation encryption key and key ID.
- Unit tests for secretbox, invitation application service and HTTP handlers.
- Optional PostgreSQL integration test for outbox create and token rotation.

## Important behavior

- API response never includes plaintext token, token hash, or encrypted token.
- `delivery_status=queued` means the encrypted delivery event is committed to PostgreSQL. No email worker/provider is included yet; delivery is a later implementation phase.
- Resend rotates the token hash on the existing pending invitation and appends a new encrypted outbox event atomically.
- Resend repeats permission checks under row locks.
- Rate limiting uses PostgreSQL so multiple API replicas share counters.
- The local encryption key must remain stable while queued events depend on it. Production should use KMS/envelope encryption and a key ring before key rotation.

## Files added

- `migrations/00004_create_outbox_and_rate_limits.sql`
- `internal/platform/secretbox/aesgcm.go`
- `internal/platform/secretbox/aesgcm_test.go`
- `internal/platform/ratelimit/postgres.go`
- `internal/platform/ratelimit/postgres_test.go`
- `internal/modules/tenancy/invitation_commands.go`
- `internal/modules/tenancy/invitation_service.go`
- `internal/modules/tenancy/invitation_service_test.go`
- `internal/modules/tenancy/invitation_outbox_integration_test.go`
- `internal/app/api/invitation_handlers.go`
- `internal/app/api/invitation_handlers_test.go`
- `docs/tenancy/phase-1.4.2-invitation-api.md`

## Files updated

- `internal/modules/tenancy/invitations.go`
- `internal/modules/tenancy/errors.go`
- `internal/app/api/router.go`
- `internal/app/api/server.go`
- `internal/app/api/tenancy_handlers.go`
- `internal/app/api/router_test.go`
- `internal/platform/config/config.go`
- `internal/platform/config/config_test.go`
- `.env.example`
- `scripts/bootstrap-env.sh`
