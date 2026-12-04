# Install Phase 1.8

This archive is an additive overlay for the Phase 1.7 MyCloud repository. Extract it at the repository root; it does not replace the repository.

1. Confirm Phase 1.7 is committed and migration 00013 is applied.
2. Back up PostgreSQL before applying schema changes.
3. Extract this ZIP into `~/workspace/mycloud` (or your repository root).
4. Run:

   ```bash
   cd ~/workspace/mycloud
   chmod +x scripts/apply-phase-1.8.sh scripts/rollback-inventory.sh
   git status -sb
   git diff --check
   ./scripts/apply-phase-1.8.sh
   ```

5. Confirm `make migrate-status` reports migration 00014 and that unit, race, vet, PostgreSQL integration, RLS, inventory, and Docker image checks pass.
6. Review the complete diff, commit, and push. Do not commit `.env` or credentials.

The migration is additive. Do not edit migration 00014 after it has been applied to a shared database; use a follow-up migration instead.
