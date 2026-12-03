# Apply MyCloud Phase 1.4.8

This ZIP is an overlay patch for the MyCloud repository snapshot at commit `21940c8`. Extract it over the existing checkout; it is not a replacement repository. The script preserves `.env` and named Docker volumes.

## Install

```bash
cd ~/workspace/mycloud
git status --short
# Commit or stash any local changes before applying the overlay.

unzip -o ~/Downloads/mycloud-phase-1.4.8.zip -d ~/workspace/mycloud
cd ~/workspace/mycloud
chmod +x scripts/apply-phase-1.4.8.sh scripts/rollback-phase-1.4.8.sh
./scripts/apply-phase-1.4.8.sh
```

The apply script starts PostgreSQL, Redis and RabbitMQ; idempotently bootstraps database roles; applies Goose migrations; transfers ownership and runtime grants; then runs formatting, unit tests, vet, race tests, all PostgreSQL integration tests and both project/tenant RLS tests.

Use Go 1.27.4 as pinned by `go.mod`. Keep the existing `.env` and `INVITATION_ENCRYPTION_KEY`; do not replace credentials or encryption keys when pending encrypted outbox events exist.

## Verify migration state

```bash
make migrate-status
make test-integration
make test-rls
```

## Rollback

Stop the API and outbox worker first, then run:

```bash
./scripts/rollback-phase-1.4.8.sh
```

The rollback asks for the confirmation string `ROLLBACK-1.4.8`, returns the Phase 1.4.8 SECURITY DEFINER helpers to `mycloud_owner`, and rolls back only the latest Goose migration. Phase 1.4.6 project RLS remains enabled.
