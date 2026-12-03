# MyCloud Phase 1.4 release-readiness patch

This is an overlay patch for the existing `github.com/dev-gopi/mycloud` checkout. It does not add or modify a Goose migration. It updates the ownership/grant transfer, CI, release documentation, ignore rules, and a PostgreSQL integration test for the identity column grants.

## Apply to an existing checkout

```bash
cd ~/workspace/mycloud
unzip -o ~/Downloads/mycloud-phase-1.4-release-readiness-fix.zip -d .
chmod +x scripts/cleanup-generated-artifacts.sh scripts/transfer-db-ownership.sh
./scripts/cleanup-generated-artifacts.sh

# Re-apply the idempotent grants/ownership configuration to the current DB.
./scripts/transfer-db-ownership.sh

make fmt
make test
make vet
go test -race ./...
make test-integration
make test-rls
make migrate-status
```

Do not rerun migrations 00009 or 00010 for this patch. Both have already been applied in the Phase 1.4.8 installation. The ownership-transfer script applies the tightened `identity.users` column privileges without changing data or migration state.

## Before commit/push

```bash
git status -sb
git diff --check
git add -A
git diff --cached --name-only
```

Review the staged paths. The expected generated-artifact deletions are the root `outbox-worker` executable and `scripts/__pycache__/*.pyc`. Do not stage `.env`, private keys, or local database dumps.

```bash
git commit -m "chore(security): complete Phase 1.4 release hardening"
git push origin main
```

## What this patch changes

- Restricts API SELECT on `identity.users` to `id`, OIDC issuer/subject, email, verification state, display name, and account status. INSERT/UPDATE remain limited to OIDC synchronization fields. The `mycloud_rls` helper is restricted to `id`, email, verification state, and account status.
- Adds an identity integration test that exercises insert/upsert using the API DB role and confirms that status updates and unrelated timestamp reads are denied.
- Runs unit/static/race checks, builds both runtime images, and executes PostgreSQL-backed integration/RLS tests in GitHub Actions.
- Tests the Phase 1.4.8 rollback and reapply path in the disposable CI database.
- Excludes and removes a local worker executable and Python bytecode from source/build artifacts.

No Phase 1.5 quota/usage functionality is included in this patch.
