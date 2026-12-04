# Installing MyCloud Phase 1.6

1. Back up the MyCloud database before applying a new migration.
2. Ensure the repository is on the Phase 1.5-complete `main` branch and the
   working tree is clean.
3. Extract the Phase 1.6 overlay at the repository root.
4. Apply the source integration patch:

   ```bash
   python3 scripts/apply-phase-1.6-overlay.py
   ```

5. Make the operational scripts executable and apply the phase:

   ```bash
   chmod +x scripts/apply-phase-1.6.sh scripts/rollback-phase-1.6.sh scripts/ensure-quota-worker-env.sh
   ./scripts/apply-phase-1.6.sh
   ```

6. Run the worker in a separate process:

   ```bash
   make run-quota-expiry-worker
   ```

The worker uses `QUOTA_WORKER_DATABASE_URL` (the dedicated `mycloud_quota_worker` login).
The first run generates an independent quota-worker password for existing Phase 1.5
`.env` files, provisions the role, and leaves `mycloud_worker` reserved for outbox work.
It defaults to a 15-second poll interval and 250 reservations per database
call. Set `QUOTA_EXPIRY_POLL_INTERVAL` and `QUOTA_EXPIRY_BATCH_SIZE` in `.env`
to override those defaults.

Do not run the rollback while a quota-expiry worker process is still running.
The rollback removes only migration 00012 and leaves Phase 1.5 migration 00011
in place.

7. After all checks pass, review and commit the patch:

   ```bash
   git diff --check
   git status -sb
   git add -A
   git commit -m "feat(quotas): add scheduled reservation expiry worker"
   git push origin main
   ```

The overlay adds source files and patches existing repository files; it does
not modify your GitHub repository until you commit and push it. Run the worker
as a separate supervised process (systemd, container runtime, or your process
manager) so it restarts after host/process failure.
