# Membership management — Organization membership management

## Scope

This implementation adds owner/admin management of organization members:

- List organization members with keyset pagination.
- Change an active or suspended member's organization role.
- Suspend an active member.
- Reactivate a suspended member.
- Remove a member and revoke their organization/project role bindings.

The API is authenticated through the existing Keycloak OIDC middleware. The repository repeats authorization inside each database transaction; it does not trust a role supplied by the caller. Every successful membership mutation also writes an immutable `audit.events` record in the same transaction.

## API

All endpoints require a valid MyCloud access token.

| Method | Path | Purpose |
|---|---|---|
| GET | `/api/v1/organizations/{organizationID}/members` | List members |
| PATCH | `/api/v1/organizations/{organizationID}/members/{memberUserID}/role` | Change organization role |
| POST | `/api/v1/organizations/{organizationID}/members/{memberUserID}/suspend` | Suspend member |
| POST | `/api/v1/organizations/{organizationID}/members/{memberUserID}/reactivate` | Reactivate suspended member |
| DELETE | `/api/v1/organizations/{organizationID}/members/{memberUserID}` | Remove member |

Role-change request:

```json
{
  "role_key": "billing_admin"
}
```

Allowed target organization roles are `admin`, `member`, and `billing_admin`. The `owner` role cannot be granted or modified through these endpoints. Ownership transfer must be a separate workflow with explicit confirmation and audit controls.

## Authorization rules

- Only active organization owners/admins with `organizations.members.manage` can use these endpoints.
- An organization admin may manage ordinary members and billing administrators, but cannot modify another admin.
- An owner may manage admins and other non-owner members.
- An organization owner (including the original organization creator) is protected from role change, suspension and removal.
- The role change is performed in one transaction: prior organization role bindings are removed and the requested role binding is inserted.
- Removing a member deletes both organization- and project-scoped role bindings, marks project memberships removed, and marks the organization membership removed in one transaction.
- Removed members must accept a new invitation to rejoin. The existing invitation acceptance path clears old project memberships and role bindings before assigning the new invited role.
- Suspension changes the organization membership to `suspended`. Existing project memberships/role bindings are retained so reactivation can restore the prior state; all resource authorization must check that the organization membership is active as well as any project membership. This is a mandatory invariant for the IAM engine before compute/network/storage APIs are exposed.
- Membership mutations append audit events transactionally. Audit actor, target and organization IDs are immutable identifiers rather than foreign keys, so audit history can survive later account or organization deletion. The database rejects row updates/deletes and truncation. In production, the runtime database role must not own the audit schema/table; migrations should use a separate owner role.

## Pagination

`page_size` is 1–100 (default 50). `page_token` is the last member's UUID. Ordering is stable by user UUID.

## Rate limits

Membership operations use the PostgreSQL rate limiter. Limits are per actor and operation: list 60/minute; role changes, suspend, reactivate and remove 10/minute each.

## Database migration

This implementation adds migration `00006_create_membership_audit_events.sql`. Apply it before starting the updated API:

```bash
make migrate-status
make migrate-up
make migrate-status
```

## Smoke test

Add `http://127.0.0.1:8766/callback` to the `mycloud-web` Keycloak client's redirect URI allowlist and `http://127.0.0.1:8766` to Web Origins.

Run the API, then from another terminal:

```bash
MYCLOUD_ORGANIZATION_ID=<organization-uuid> \
MYCLOUD_MEMBER_EMAIL=<active-member-email> \
MYCLOUD_ADMIN_EMAIL=<owner-email> \
python3 scripts/membership-smoke-test.py
```

The helper performs a browser Authorization Code + PKCE login, lists members, changes the target role to `billing_admin` and back to `member`, suspends the member and reactivates them. It deliberately does not remove a member; destructive removal is covered by the PostgreSQL integration test.

## Verification query

```sql
SELECT
    u.email,
    m.status AS membership_status,
    COALESCE(array_agg(DISTINCT r.role_key) FILTER (WHERE r.role_key IS NOT NULL), ARRAY[]::text[]) AS organization_roles
FROM tenancy.organization_memberships m
JOIN identity.users u ON u.id = m.user_id
LEFT JOIN iam.role_bindings rb
  ON rb.organization_id = m.organization_id
 AND rb.user_id = m.user_id
 AND rb.scope_type = 'organization'
 AND rb.project_id IS NULL
LEFT JOIN iam.roles r ON r.id = rb.role_id AND r.scope_type = 'organization'
WHERE m.organization_id = '<organization-uuid>'::uuid
GROUP BY u.id, u.email, m.status
ORDER BY u.email;
```

## Out of scope

- Project-level membership management (separate implementation).
- Ownership transfer.
- Organization deletion or suspension workflows.
- Customer-facing self-service frontend.
- Full resource IAM policy evaluation and PostgreSQL RLS (required before cloud resource APIs are exposed).
