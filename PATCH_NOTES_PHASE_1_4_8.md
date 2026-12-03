# MyCloud Phase 1.4.8 — Tenant-wide PostgreSQL RLS

## Included

- Migration `00009_enable_tenant_row_level_security.sql`.
- Forced RLS for organizations, organization memberships, project memberships, invitations, IAM role bindings and audit events; the existing project RLS remains enabled.
- Transaction-local `mycloud.organization_id` support and SHA-256 invitation token-hash context in `internal/platform/dbscope`.
- RLS-aware organization, membership, invitation and invitation-acceptance repository transactions.
- Invitation recipient policies bind token possession to an active identity with a verified matching email; UPDATE validates the old pending row separately from the accepted/expired new row.
- Invitations are restricted to member/billing_admin for owners/admins and admin for owners only; owner-role invitations are forbidden. Invitation acceptance can only grant the role stored on the invitation; owner/project-admin bootstrap is restricted to the creator.
- IAM role-binding writes require the dedicated `iam.role_bindings.manage` permission, separate from member management; only an owner can assign the owner role.
- Append-only, tenant-scoped audit policies.
- Outbox worker invitation validation through a narrow SECURITY DEFINER function, without direct invitation/organization table reads.
- Ownership transfer for the new SECURITY DEFINER helpers and explicit owner maintenance policy for project RLS cleanup.
- Integration test `TestTenantRLSPhase148Integration` and expanded `make test-rls` target.
- One-command apply and rollback scripts.
- Column-level API SELECT/INSERT/UPDATE grants on `identity.users`; the API can read only OIDC identifiers, membership display fields and account status, but not identity timestamps or unrelated columns.
- PostgreSQL-backed CI with migration/role setup, integration/RLS tests, rollback/reapply verification, and API/outbox runtime image builds.
- Generated local worker binary and Python bytecode cleanup/ignore rules.

## Apply

Extract the patch over the current checkout, then run:

```bash
cd ~/workspace/mycloud
chmod +x scripts/apply-phase-1.4.8.sh
./scripts/apply-phase-1.4.8.sh
```

The apply script does not delete volumes or replace `.env`. It uses the existing development secrets and database.

## Verify separately

```bash
make test
make vet
go test -race ./...
make test-integration
make test-rls
```

## Security model

`mycloud_app` remains non-superuser and NOBYPASSRLS. Its `identity.users` privileges are column-scoped: it can insert OIDC-synchronized identity fields and update profile/authentication fields, but cannot update account status or immutable issuer/subject identifiers. `mycloud_worker` can process outbox events and call only the invitation validation predicate. `mycloud_migrator` can SET ROLE to `mycloud_owner`, but neither owner nor runtime roles can assume `mycloud_rls`. The `mycloud_rls` role is NOLOGIN, has BYPASSRLS solely for constrained SECURITY DEFINER helpers, and has SELECT-only access to the dependencies required by those functions. Its `identity.users` reads are restricted to `id`, `email`, `email_verified`, and `status`.

## Rollback

After stopping API/worker processes, use:

```bash
./scripts/rollback-phase-1.4.8.sh
```

The script verifies that migration 00010 is the latest applied version, transfers Phase 1.4.8 helper ownership back to `mycloud_owner`, and rolls back migrations 00010 and 00009. This disables tenant-wide RLS on the six Phase 1.4.8 tables. Migration 00008 and project RLS remain in place. Take a database backup and stop API/worker processes before using it.
