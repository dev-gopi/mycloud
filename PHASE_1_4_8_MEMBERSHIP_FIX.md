# MyCloud Phase 1.4.8 — Membership fixture sequencing fix

## Why this patch exists

Migration 00009 intentionally restricts bootstrap membership creation:

1. An organization creator may create their own first active organization membership.
2. The creator may then grant their own `owner` role through the dedicated bootstrap branch.
3. Only after that owner role exists may the owner create memberships for other users.

Project membership follows the same pattern:

1. A project creator may create their own first active project membership.
2. The creator may then grant their own project `admin` role.
3. Only after that role exists may the project admin add other project members.

Two integration tests previously inserted creator and ordinary-member rows in one multi-row INSERT before the owner/admin role bindings existed. PostgreSQL evaluates RLS for every inserted row, so the ordinary-member rows correctly failed the policy.

## Files

- `internal/modules/iam/repository_integration_test.go`
- `internal/modules/tenancy/membership_integration_test.go`

Both fixtures now follow the production authorization bootstrap order. No SQL migration or database privilege change is required.

## Apply

Extract this ZIP at the repository root, then run:

```bash
make fmt
make test
make vet
go test -race ./...
make test-integration
make test-rls
```

Migration 00009 and 00010 are already applied in the target environment. Do not rerun or roll them back for this test-fixture-only fix.
