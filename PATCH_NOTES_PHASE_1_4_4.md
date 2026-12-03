# MyCloud Phase 1.4.4 — Organization membership management

## Included

- Organization-member response model and UUID-keyset pagination.
- Membership application/service layer with actor-scoped PostgreSQL rate limits.
- Repository operations for member listing, role replacement, suspension, reactivation and removal.
- Transactional authorization checks using the existing `organizations.members.manage` permission.
- Protection for every organization owner and the original organization creator. Ownership transfer is intentionally separate.
- Admins cannot grant the admin role or modify another admin; owners can manage non-owner admins.
- Removal deletes organization/project role bindings and marks project memberships removed before marking the organization membership removed.
- Authenticated REST endpoints for list/change-role/suspend/reactivate/remove.
- Transactional append-only audit events for membership mutations.
- Unit tests, handler tests, PostgreSQL integration tests, and a non-destructive real-Keycloak smoke test.
- `make identity-mail-up` and self-registration instructions so invitees do not need an administrator to pre-create Keycloak accounts.

## Files added or updated

- `migrations/00006_create_membership_audit_events.sql`
- `internal/modules/tenancy/members.go`
- `internal/modules/tenancy/membership_repository.go`
- `internal/modules/tenancy/membership_service.go`
- `internal/modules/tenancy/membership_service_test.go`
- `internal/modules/tenancy/membership_integration_test.go`
- `internal/app/api/membership_handlers.go`
- `internal/app/api/membership_handlers_test.go`
- `internal/app/api/router.go`
- `internal/app/api/server.go`
- `internal/app/api/tenancy_handlers.go`
- `scripts/membership-smoke-test.py`
- `docs/tenancy/phase-1.4.4-membership-management.md`
- `docs/identity/invited-user-self-registration.md`
- `Makefile`, `README.md`

## Database migration required

Apply migration `00006_create_membership_audit_events.sql` with `make migrate-up`. It creates append-only membership audit events. Audit actor, target and organization IDs are immutable identifiers without foreign keys, so audit history survives later hard deletion of an organization or user. Database triggers reject row UPDATE/DELETE and TRUNCATE.

The PostgreSQL integration test deletes its temporary identity and tenant fixtures but intentionally leaves its immutable audit events. A small number of audit rows will therefore accumulate in a development database when the integration test is run repeatedly.

**Production requirement:** use a separate migration-owner role. The API runtime database role must not own the audit schema/table. A table owner or superuser can alter or disable triggers.

## Apply and verify

```bash
unzip -o ~/Downloads/mycloud-phase1.4.4-membership-patch.zip -d .
make tidy
make fmt
make test
make vet
go test -race ./...
make migrate-status
make migrate-up
make migrate-status
make test-integration
```

## Authorization and lifecycle behavior

- Only active organization owners/admins with `organizations.members.manage` can manage members.
- An admin can grant `member` or `billing_admin`, but cannot grant `admin` or modify another admin.
- An owner can manage non-owner admins and ordinary members.
- All organization owners and the original organization creator are protected from role change, suspension and removal through these endpoints. Ownership transfer is a separate future workflow.
- Suspension retains project memberships and project role bindings to allow reactivation. Every resource authorization check must also require active organization membership; this is mandatory before compute/network/storage APIs are exposed.
- Removal deletes all role bindings and marks project and organization memberships `removed`. Rejoining requires a fresh invitation.
- Repeating a status operation that is already in the requested state is idempotent and does not append another audit event.
- Membership audit rows are written in the same transaction as the membership mutation.

## API routes

- `GET /api/v1/organizations/{organizationID}/members`
- `PATCH /api/v1/organizations/{organizationID}/members/{memberUserID}/role`
- `POST /api/v1/organizations/{organizationID}/members/{memberUserID}/suspend`
- `POST /api/v1/organizations/{organizationID}/members/{memberUserID}/reactivate`
- `DELETE /api/v1/organizations/{organizationID}/members/{memberUserID}`

## Real-Keycloak smoke test

Add this callback to `Clients → mycloud-web → Valid redirect URIs`:

```text
http://127.0.0.1:8766/callback
```

Add this to Web Origins:

```text
http://127.0.0.1:8766
```

Then run the API and:

```bash
MYCLOUD_ORGANIZATION_ID=<organization-uuid> \
MYCLOUD_MEMBER_EMAIL=<active-member-email> \
MYCLOUD_ADMIN_EMAIL=<owner-email> \
python3 scripts/membership-smoke-test.py
```

The helper lists members, changes the target member's role to `billing_admin` and back to `member`, suspends and reactivates the member. It intentionally does not perform destructive removal; PostgreSQL integration tests cover removal.

## Self-registration instead of manually creating invitees

The earlier manual Keycloak user was a test-fixture workaround. The previous acceptance API required an authenticated, email-verified identity; it did not create identity-provider accounts. To let invitees create their own account:

1. Run `make identity-mail-up`.
2. In realm `mycloud`, open **Realm settings → Login** and enable **User registration**, **Verify email**, and **Login with email**. Keep duplicate emails disabled.
3. In **Realm settings → Email**, configure SMTP host `mailpit`, port `1025`, no authentication, SSL or StartTLS (local development only).
4. Invite a new email address that does not yet exist in Keycloak. The invitee selects **Register** on the Keycloak login screen, verifies that same email in Mailpit and completes registration.
5. The invitee signs in and accepts the invitation. Registration alone does not grant organization access; the one-time invitation and verified-email match remain required.

See `docs/identity/invited-user-self-registration.md` and the [Keycloak 26.8 Server Administration Guide](https://www.keycloak.org/docs/26.8.0/server_admin/).

The browser-based customer acceptance page is not included yet; the current smoke-test helper still asks the operator to paste the invitation token from the email fragment.
