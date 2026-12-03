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

`mycloud_app` remains non-superuser and NOBYPASSRLS. `mycloud_worker` can process outbox events and call only the invitation validation predicate. `mycloud_migrator` can SET ROLE to `mycloud_owner`, but neither owner nor runtime roles can assume `mycloud_rls`. The `mycloud_rls` role is NOLOGIN, has BYPASSRLS solely for constrained SECURITY DEFINER helpers, and has SELECT-only access to the dependencies required by those functions.

## Rollback

After stopping API/worker processes, use:

```bash
./scripts/rollback-phase-1.4.8.sh
```

The script transfers the new helper-function ownership back to `mycloud_owner` as PostgreSQL administrator and then rolls back the latest Goose migration. Migration `00008` and project RLS remain in place.
