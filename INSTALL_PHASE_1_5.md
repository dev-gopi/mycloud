# Install Phase 1.5

Prerequisites: Phase 1.4.8 is already applied through migration `00010`; `.env` exists and retains the original invitation encryption key; Go 1.27.4 and Docker Compose are available.

Run:

```bash
chmod +x scripts/apply-phase-1.5.sh
./scripts/apply-phase-1.5.sh
```

The script starts PostgreSQL/Redis/RabbitMQ, runs the idempotent DB-role bootstrap, applies outstanding migrations (including `00011`), reapplies ownership/grants, then runs unit, vet, race, integration, RLS and quota integration tests. It does not remove Docker volumes.

Rollback only the Phase 1.5 migration with:

```bash
chmod +x scripts/rollback-phase-1.5.sh
./scripts/rollback-phase-1.5.sh
```

Rollback is destructive to quota configuration and reservation history. Back up PostgreSQL, stop API/outbox-worker processes, and type the explicit confirmation string when prompted. It refuses to run unless migration `00011` is the latest applied migration.
