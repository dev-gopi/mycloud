# MyCloud Phase 1.4.6 — PostgreSQL RLS & project tenant isolation

## Included

- Migration `00008_enable_project_row_level_security.sql`.
- `internal/platform/dbscope`: transaction-local user/organization context helper.
- RLS-aware project create/list/get repository transactions.
- RLS-aware IAM authorization transactions.
- Updates to IAM and membership PostgreSQL integration fixtures/cleanup.
- `TestProjectRLSIsolationIntegration` for row visibility, cross-tenant denial, failed cross-tenant insert, and pooled-connection context reset.
- `make test-rls` convenience target.
- `docs/security/postgresql-rls.md` describing policy scope and limitations.

## Apply

```bash
unzip -o ~/Downloads/mycloud-phase1.4.6-rls.zip -d .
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

Run the full integration target with the existing `.env` `DATABASE_URL`. It connects as `mycloud_app`; migration 00008 intentionally refuses a superuser or `BYPASSRLS` migration role.

## Scope limitation

This release enables RLS on `tenancy.projects` only. It does not claim that every tenant-bearing table is protected yet. The next RLS expansion must cover organizations, memberships, invitations, role bindings, audit data, and the future compute/network/storage tables, with repository operations moved onto tenant-scoped transactions before each table is enabled.

## Important security note

Tenant context is set with transaction-local PostgreSQL settings and cleared automatically when the transaction ends. Never change this to session-level `SET` on a pooled connection. The current development database role owns the database objects; `FORCE ROW LEVEL SECURITY` makes policies apply to table-owner queries, but production must introduce separate migration-owner and least-privilege runtime roles.
