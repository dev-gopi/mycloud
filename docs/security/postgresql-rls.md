# PostgreSQL Row-Level Security (Phase 1.4.6)

## Scope of this phase

This phase enables and forces PostgreSQL RLS on `tenancy.projects` only. It is an incremental rollout: the other tenant-bearing tables (`organizations`, memberships, invitations, role bindings, audit records, and future compute/network/storage tables) are not yet RLS-protected. They must be migrated with equivalent scoped transaction handling before the platform is exposed to external customers.

## Transaction-local tenant context

Every application query that touches `tenancy.projects` must run inside a transaction and call:

```go
 tx, err := dbscope.BeginTenantTx(ctx, pool, authenticatedUserID, organizationID)
```

or, when the caller already opened a transaction:

```go
if err := dbscope.SetTenantContext(ctx, tx, authenticatedUserID, organizationID); err != nil {
    return err
}
```

The helper uses PostgreSQL `set_config(..., true)`, equivalent to `SET LOCAL`. The setting lasts only for the current transaction and is automatically cleared on commit or rollback. The query must execute on that same `pgx.Tx` connection. Do not set these values on the pooled connection with session-level `SET`.

The RLS policy reads `mycloud.user_id`. `mycloud.organization_id` is also populated as context for the next rollout, but the current project policies derive the organization from each row and verify membership/permissions against it. A mismatched organization hint therefore cannot expand access.

## Project policy behavior

- SELECT: requires an active identity and organization membership plus either organization-scoped `projects.read` or an explicit project-scoped `projects.read` binding.
- INSERT: requires organization-scoped `projects.create`.
- UPDATE: requires organization-scoped or project-scoped `projects.update`.
- DELETE: requires organization-scoped or project-scoped `projects.delete`.
- Missing/invalid transaction context returns no visible rows and fails writes closed.
- `FORCE ROW LEVEL SECURITY` applies policies to the table owner as well.

The existing API IAM middleware remains mandatory. RLS is an additional data-layer boundary, not a replacement for route/service authorization. For example, an organization-level project-list permission does not automatically grant the project-scoped IAM permission required by `GET /projects/{projectID}`.

## Database role requirement

Migration `00008` aborts when run by a superuser or a role with `BYPASSRLS`. The local `mycloud_app` role created by the bootstrap is a normal non-superuser role and is expected to execute the migration. Do not run the migration with the `postgres` administrative URL.

For production, a separate migration owner and a least-privilege runtime role should be introduced. The current development bootstrap uses `mycloud_app` as the database owner, so although `FORCE ROW LEVEL SECURITY` makes policies apply to it, the role can still alter schema objects. This is not the final production privilege separation model.

## Threat model limitation

Transaction-local custom settings are trusted application context. They prevent accidental unscoped queries and cross-tenant row reads through normal repository code. They do not protect against arbitrary SQL execution under the application database role: a successful SQL injection could attempt to change custom settings. Continue using parameterized SQL, never expose database credentials to customers, and retain IAM checks. Production hardening will further separate migration and runtime privileges and review database function ownership.

## Verification

Run the full integration suite:

```bash
make test-integration
```

Or only the project RLS test:

```bash
make test-rls
```

`TestProjectRLSIsolationIntegration` verifies:

1. no project rows are visible without tenant context;
2. tenant A cannot read tenant B's project;
3. tenant B cannot read tenant A's project;
4. a mismatched organization hint does not grant access;
5. a cross-tenant project INSERT is rejected with SQLSTATE `42501`;
6. transaction-local context does not leak when a pgxpool connection is reused.
