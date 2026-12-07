# Development and operations scripts

Scripts are local operator tooling, not production orchestration by default.

- `mycloud-dev.sh`: builds and supervises local Go processes and Compose dependencies.
- `bootstrap-env.sh`, `bootstrap-db-roles.sh`, `transfer-db-ownership.sh`, `ensure-quota-worker-env.sh`: local environment and least-privilege DB bootstrap.
- `apply-platform.sh`: migration and verification workflow.
- `reconcile-keycloak-web-client.py`: reconcile the local realm self-registration and verified-email settings on existing Keycloak volumes, then align the public SPA redirect/web origin with `PUBLIC_APP_URL` while preserving PKCE S256.
- `generate-dev-host-agent-pki.sh`: generates development mTLS certificates for the provisioning worker and host agent.
- `project-check.sh`: runs `go test ./...`, `go vet ./...`, and `docker compose config --quiet`.
- `cleanup-generated-artifacts.sh`: removes local generated build/dev artifacts.
- `rollback-*.sh`: destructive migration rollback helpers for development recovery (`rollback-inventory.sh`, `rollback-reservation-expiry.sh`, `rollback-tenant-rls.sh`, `rollback-usage-metering.sh`).
- `*-smoke-test.py`: focused development workflows; read each script's `--help` before use.

Do not put secrets in command-line arguments, shell history, scripts or committed logs. Local `.env`, host credentials, private keys and development PKI are ignored by Git.

When the supervisor starts its local provisioning worker, it first stops an older
Compose-profile `provisioning-worker` container to avoid unintentionally running two
local consumers. `./scripts/mycloud-dev.sh down` stops both the supervisor-managed
processes and the Compose provisioning-worker service, while preserving volumes.
PostgreSQL leases still protect job claiming if operators intentionally run multiple
workers outside this supervisor.
