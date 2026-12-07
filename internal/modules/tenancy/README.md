# Tenancy domain

**Owner:** organization and project creation/lookup, organization and project membership, invitation persistence/acceptance, membership role/status changes and tenant-scoped repository operations.

Project membership management is exposed through the project IAM API. Project members must already be active organization members; the API supports listing, adding, role replacement, suspension, reactivation and removal. Project administrator changes are serialized on the project row, the creator and last active project administrator are protected, and project membership mutations append audit events in the same transaction. The embedded console does not yet expose these project-specific workflows.

The `internal/modules/organizations` and `internal/modules/projects` directories are intentionally deferred to avoid duplicating these aggregates. Authorization policy is evaluated by `internal/modules/iam`; RLS and tenant transaction context are implemented in `internal/platform/dbscope` and migrations.

Invitations are bound to verified OIDC email identities. Project membership does not send a second invitation: users first join the organization through the existing invitation flow, then an authorized project manager can add them to a project. Do not add password handling here: Keycloak owns user credentials. Invitation email is persisted to the PostgreSQL outbox and delivered by `internal/modules/notifications/outbox`.
