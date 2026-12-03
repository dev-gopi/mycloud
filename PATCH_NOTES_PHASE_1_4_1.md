# MyCloud Phase 1.4.1 patch

## Apply

From the MyCloud repository root:

```bash
unzip -o ~/Downloads/mycloud-phase1.4.1-invitations.zip -d .
```

Do not replace `.env` or existing migrations.

## Files added

- `migrations/00003_create_organization_invitations.sql`
- `internal/modules/tenancy/invitations.go`
- `internal/modules/tenancy/invitations_test.go`
- `internal/modules/tenancy/invitations_integration_test.go`
- `docs/tenancy/phase-1.4.1-invitations.md`

## Preconditions

- Phase 1.3 organization/project schema is applied.
- `iam.roles` and `iam.role_permissions` contain the seeded organization owner/admin roles and `organizations.members.manage` permission.
- The API is not publicly exposed; this phase does not add HTTP routes.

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

## Notes

This phase adds persistence and repository primitives only. It does not send email, expose invitation tokens over HTTP, accept invitations, or create membership records for invitees. Those are separate phases.
