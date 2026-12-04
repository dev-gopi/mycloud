# Organization and project management — Organization and project management

This patch introduces the first authenticated tenant-management API. It assumes the initial migration `00002_create_identity_tenancy_iam.sql` has already been applied and that OIDC identity synchronization OIDC verification and identity synchronization are active.

## Endpoints

All endpoints below require a valid MyCloud API access token.

| Method | Path | Purpose |
|---|---|---|
| POST | `/api/v1/organizations` | Create an organization; creator becomes owner |
| GET | `/api/v1/organizations` | List active organizations where the caller is an active member |
| GET | `/api/v1/organizations/{organizationID}` | Read an organization where the caller is an active member |
| POST | `/api/v1/organizations/{organizationID}/projects` | Create a project when the caller has `projects.create` at organization scope |
| GET | `/api/v1/organizations/{organizationID}/projects` | List projects visible through project membership or organization-level `projects.read` |
| GET | `/api/v1/projects/{projectID}` | Read a project visible through project membership or organization-level `projects.read` |

### Create organization

```http
POST /api/v1/organizations
Authorization: Bearer <access-token>
Content-Type: application/json

{"name":"Example Organization","slug":"example-org"}
```

The operation is transactional: organization, active creator membership, and the system `owner` role binding are committed together. A duplicate slug returns HTTP 409.

### Create project

```http
POST /api/v1/organizations/<organization-id>/projects
Authorization: Bearer <access-token>
Content-Type: application/json

{"name":"Development","slug":"development"}
```

The API checks the `projects.create` organization permission inside the database transaction, locks the membership and authorization rows used for the decision, creates the project, creates the creator's project membership, and assigns the project `admin` role in the same transaction.

## Pagination

List endpoints accept:

- `page_size`: optional integer from 1 to 100; default 50.
- `page_token`: optional UUID returned as `next_page_token` from the previous page.

The initial cursor is the last resource UUID from the previous page. Resource IDs are immutable. This is a bounded keyset cursor; a future API revision may introduce an opaque, versioned cursor format.

## Security behavior

- The Keycloak access token is validated before identity synchronization.
- Local identity is resolved using `(issuer, subject)`, never email.
- The API derives the caller's local user ID from the synchronized identity context; it does not accept a caller-supplied user ID.
- Organization and project queries are scoped to the authenticated user's memberships or granted organization-level permissions.
- A resource that is absent or not visible to the caller is returned as HTTP 404 to avoid leaking its existence.
- Request JSON rejects unknown fields and is limited to 1 MiB.
- The owner and project-admin assignments are written transactionally with their resources.

## Scope limitations

This implementation does not yet include invitations, membership mutation, project role mutation, deletion APIs, quotas, resource tags, organization suspension workflows, PostgreSQL RLS policies, or audit-event persistence. Those must be added before opening the platform to untrusted customers. Application-level authorization in this implementation is not a replacement for the planned database RLS defense-in-depth layer.

## Verification

Run:

```bash
make tidy
make fmt
make test
make vet
go test -race ./...
```

Then run the local authenticated smoke test:

```bash
python3 scripts/tenant-smoke-test.py
```

The smoke test creates one uniquely named organization and one project. It intentionally leaves them in the development database for inspection.
