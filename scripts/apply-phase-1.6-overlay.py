#!/usr/bin/env python3
"""Apply the Phase 1.6 source overlay to the MyCloud repository."""
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent


def read(rel: str) -> str:
    path = ROOT / rel
    if not path.is_file():
        raise SystemExit(f"Required source file is missing: {rel}")
    return path.read_text(encoding="utf-8")


def add_once(rel: str, marker: str, addition: str, description: str) -> None:
    path = ROOT / rel
    current = read(rel)
    if addition.strip() in current:
        print(f"Already present: {description}")
        return
    if marker not in current:
        raise SystemExit(f"Cannot patch {rel}: insertion marker not found: {marker!r}")
    path.write_text(current.replace(marker, addition + marker, 1), encoding="utf-8")
    print(f"Patched: {rel}")


def replace_once(rel: str, old: str, new: str, description: str) -> None:
    path = ROOT / rel
    current = read(rel)
    if new in current:
        print(f"Already present: {description}")
        return
    if old not in current:
        raise SystemExit(f"Cannot patch {rel}: expected source block not found for {description}")
    path.write_text(current.replace(old, new, 1), encoding="utf-8")
    print(f"Patched: {rel}")

def replace_all(rel: str, old: str, new: str, description: str, expected_count: int) -> None:
    path = ROOT / rel
    current = read(rel)
    old_count = current.count(old)
    if old_count:
        current = current.replace(old, new)
        path.write_text(current, encoding="utf-8")
        print(f"Patched {rel}: replaced {old_count} occurrence(s) for {description}")
        return
    if current.count(new) >= expected_count:
        print(f"Already present: {description}")
        return
    raise SystemExit(f"Cannot patch {rel}: expected {expected_count} occurrences for {description}")


# Preflight the version-sensitive configuration blocks before changing existing files.
config = read("internal/platform/config/config.go")
load_block = '''func Load() (Config, error) {
	return load(true, "DATABASE_URL")
}

// LoadForWorker loads shared database, environment, and secret configuration
// without requiring API-only OIDC settings. Background workers do not accept
// customer HTTP requests and should not depend on an identity-provider URL.
func LoadForWorker() (Config, error) {
	return load(false, "OUTBOX_DATABASE_URL")
}

func load(requireOIDC bool, databaseEnv string) (Config, error) {'''
load_replacement = '''func Load() (Config, error) {
	return load(true, "DATABASE_URL", true)
}

// LoadForWorker loads shared database, environment, and invitation secret
// configuration without requiring API-only OIDC settings.
func LoadForWorker() (Config, error) {
	return load(false, "OUTBOX_DATABASE_URL", true)
}

// LoadForQuotaWorker loads the dedicated worker database URL without requiring
// OIDC settings or the invitation encryption key (the quota worker handles no
// encrypted invitation payloads).
func LoadForQuotaWorker() (Config, error) {
	return load(false, "QUOTA_WORKER_DATABASE_URL", false)
}

func load(requireOIDC bool, databaseEnv string, requireInvitationEncryptionKey bool) (Config, error) {'''
if load_replacement not in config and load_block not in config:
    raise SystemExit("Cannot patch config.go: Load/load source block differs from the expected Phase 1.5 version")
key_block = '''\tif encryptionKeyRaw != "" {
\t\tinvitationEncryptionKey, err = base64.StdEncoding.DecodeString(encryptionKeyRaw)
\t\tif err != nil || len(invitationEncryptionKey) != 32 {
\t\t\treturn Config{}, fmt.Errorf("INVITATION_ENCRYPTION_KEY must be standard base64 encoding of exactly 32 random bytes")
\t\t}
\t} else {
\t\treturn Config{}, fmt.Errorf("INVITATION_ENCRYPTION_KEY is required and must contain 32 random bytes encoded as base64")
\t}'''
key_read_block = '''	encryptionKeyRaw := strings.TrimSpace(os.Getenv("INVITATION_ENCRYPTION_KEY"))'''
key_read_replacement = '''	var encryptionKeyRaw string
	if requireInvitationEncryptionKey {
		encryptionKeyRaw = strings.TrimSpace(os.Getenv("INVITATION_ENCRYPTION_KEY"))
	}'''
if key_read_replacement not in config and key_read_block not in config:
    raise SystemExit("Cannot patch config.go: invitation-key environment access differs from the expected version")
key_replacement = '''\tif requireInvitationEncryptionKey {
\t\tif encryptionKeyRaw == "" {
\t\t\treturn Config{}, fmt.Errorf("INVITATION_ENCRYPTION_KEY is required and must contain 32 random bytes encoded as base64")
\t\t}
\t\tinvitationEncryptionKey, err = base64.StdEncoding.DecodeString(encryptionKeyRaw)
\t\tif err != nil || len(invitationEncryptionKey) != 32 {
\t\t\treturn Config{}, fmt.Errorf("INVITATION_ENCRYPTION_KEY must be standard base64 encoding of exactly 32 random bytes")
\t\t}
\t}'''
if key_replacement not in config and key_block not in config:
    raise SystemExit("Cannot patch config.go: invitation-key validation block differs from the expected version")

# Commit config changes only after the source preflight passes.
if all(block in config for block in (load_replacement, key_read_replacement, key_replacement)):
    print("Already present: internal/platform/config/config.go quota worker loader")
else:
    config = (config.replace(load_block, load_replacement, 1)
              .replace(key_read_block, key_read_replacement, 1)
              .replace(key_block, key_replacement, 1))
    (ROOT / "internal/platform/config/config.go").write_text(config, encoding="utf-8")
    print("Patched: internal/platform/config/config.go")

# New config tests reuse setBaseEnv from the existing config test package.

# Docker: add a separate unprivileged runtime target while keeping api-runtime last.
add_once(
    "Dockerfile",
    "# Keep API runtime last so `docker build .` remains backward-compatible.\n",
    '''FROM go-base AS quota-expiry-worker-builder
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \\
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" \\
    -o /out/mycloud-quota-expiry-worker ./cmd/quota-expiry-worker

FROM gcr.io/distroless/static-debian13:nonroot AS quota-expiry-worker-runtime
COPY --from=quota-expiry-worker-builder /out/mycloud-quota-expiry-worker /mycloud-quota-expiry-worker
USER nonroot:nonroot
ENTRYPOINT ["/mycloud-quota-expiry-worker"]
''',
    "quota-expiry-worker-runtime",
)

# Makefile commands.
replace_once(
    "Makefile",
    "build-api-image build-outbox-worker-image clean-dev",
    "build-api-image build-outbox-worker-image build-quota-expiry-worker-image run-quota-expiry-worker test-quota-expiry-worker clean-dev",
    "Makefile worker targets",
)
add_once(
    "Makefile",
    "run-outbox-worker: env ## Run the invitation email outbox worker\n\t@set -a; source ./.env; set +a; $(GO) run ./cmd/outbox-worker\n\n",
    "run-quota-expiry-worker: env ## Run the quota reservation expiry worker\n\t@set -a; source ./.env; set +a; $(GO) run ./cmd/quota-expiry-worker\n\n",
    "run-quota-expiry-worker",
)
add_once(
    "Makefile",
    "build-outbox-worker-image: ## Build the unprivileged outbox worker runtime image\n\tdocker build --target outbox-worker-runtime -t mycloud-outbox-worker:local .\n",
    "build-quota-expiry-worker-image: ## Build the unprivileged quota expiry worker runtime image\n\tdocker build --target quota-expiry-worker-runtime -t mycloud-quota-expiry-worker:local .\n\n",
    "build-quota-expiry-worker-image",
)
add_once(
    "Makefile",
    "test-quota-integration: env ## Run PostgreSQL quota and reservation integration tests\n\t@set -a; source ./.env; set +a; MYCLOUD_TEST_DATABASE_URL=\"$$DATABASE_URL\" MYCLOUD_TEST_CLEANUP_DATABASE_URL=\"$$MIGRATION_DATABASE_URL\" $(GO) test -count=1 -v ./internal/modules/quotas -run '^TestQuotaReservationAndTenantIsolationIntegration$$'\n",
    "test-quota-expiry-worker: env ## Run the quota expiry worker privilege/integration test\n\t@set -a; source ./.env; set +a; MYCLOUD_TEST_DATABASE_URL=\"$$DATABASE_URL\" MYCLOUD_TEST_QUOTA_WORKER_DATABASE_URL=\"$$QUOTA_WORKER_DATABASE_URL\" MYCLOUD_TEST_CLEANUP_DATABASE_URL=\"$$MIGRATION_DATABASE_URL\" $(GO) test -count=1 -v ./internal/modules/quotas -run '^TestQuotaExpiryWorkerIntegration$$'\n\n",
    "test-quota-expiry-worker",
)

# CI builds the new worker and applies/rolls back/reapplies migration 00012.
add_once(
    ".github/workflows/ci.yml",
    "      - name: Build outbox worker runtime image\n        run: docker build --target outbox-worker-runtime -t mycloud-outbox-worker:ci .\n",
    "      - name: Build quota expiry worker runtime image\n        run: docker build --target quota-expiry-worker-runtime -t mycloud-quota-expiry-worker:ci .\n",
    "CI quota expiry worker image build",
)
replace_all(
    ".github/workflows/ci.yml",
    "run: ./scripts/apply-phase-1.5.sh",
    "run: ./scripts/apply-phase-1.6.sh",
    "CI Phase 1.6 apply and reapply",
    expected_count=2,
)
replace_once(
    ".github/workflows/ci.yml",
    "Apply Phase 1.5 and run PostgreSQL integration/RLS tests",
    "Apply Phase 1.6 and run PostgreSQL integration/RLS/worker tests",
    "CI Phase 1.6 apply step label",
)
replace_once(
    ".github/workflows/ci.yml",
    "Verify Phase 1.5-only rollback",
    "Verify Phase 1.6-only rollback",
    "CI Phase 1.6 rollback step label",
)
replace_once(
    ".github/workflows/ci.yml",
    "Reapply Phase 1.5 and verify database tests again",
    "Reapply Phase 1.6 and verify database tests again",
    "CI Phase 1.6 reapply step label",
)
replace_once(
    ".github/workflows/ci.yml",
    "printf 'ROLLBACK-1.5\\n' | ./scripts/rollback-phase-1.5.sh",
    "printf 'ROLLBACK-1.6\\n' | ./scripts/rollback-phase-1.6.sh",
    "CI Phase 1.6 rollback",
)

# Add a separate, least-privilege database login for quota expiry. The
# existing mycloud_worker login remains limited to outbox/invitation work.
add_once(
    "scripts/bootstrap-db-roles.sql",
    "\\getenv worker_password MYCLOUD_WORKER_DB_PASSWORD\n",
    "\\getenv quota_worker_password MYCLOUD_QUOTA_WORKER_DB_PASSWORD\n",
    "quota worker password input",
)
quota_worker_role_sql = r"""SELECT format(
    'CREATE ROLE mycloud_quota_worker
     LOGIN NOINHERIT NOSUPERUSER NOCREATEDB
     NOCREATEROLE NOREPLICATION NOBYPASSRLS
     PASSWORD %L',
    :'quota_worker_password'
)
WHERE NOT EXISTS (
    SELECT 1 FROM pg_roles WHERE rolname = 'mycloud_quota_worker'
)
\gexec

SELECT format(
    'ALTER ROLE mycloud_quota_worker
     LOGIN NOINHERIT NOSUPERUSER NOCREATEDB
     NOCREATEROLE NOREPLICATION NOBYPASSRLS
     PASSWORD %L',
    :'quota_worker_password'
)
\gexec

"""
add_once(
    "scripts/bootstrap-db-roles.sql",
    "-- 5. Explicit role switching without automatic inheritance.\n",
    quota_worker_role_sql,
    "quota worker login role",
)

replace_once(
    "scripts/bootstrap-db-roles.sh",
    'set -a\nsource "$ROOT_DIR/.env"',
    './scripts/ensure-quota-worker-env.sh\n\nset -a\nsource "$ROOT_DIR/.env"',
    "ensure dedicated quota worker environment",
)
replace_once(
    "scripts/bootstrap-db-roles.sh",
    ': "${MYCLOUD_WORKER_DB_PASSWORD:?Missing worker password}"\n',
    ': "${MYCLOUD_WORKER_DB_PASSWORD:?Missing worker password}"\n: "${MYCLOUD_QUOTA_WORKER_DB_PASSWORD:?Missing quota worker password}"\n',
    "quota worker password validation",
)
_old_worker_env = '    -e "MYCLOUD_WORKER_DB_PASSWORD=$MYCLOUD_WORKER_DB_PASSWORD" ' + "\\\n"
_new_worker_env = _old_worker_env + '    -e "MYCLOUD_QUOTA_WORKER_DB_PASSWORD=$MYCLOUD_QUOTA_WORKER_DB_PASSWORD" ' + "\\\n"
replace_once(
    "scripts/bootstrap-db-roles.sh",
    _old_worker_env,
    _new_worker_env,
    "pass quota worker password to role bootstrap",
)

replace_once(
    "scripts/bootstrap-db-roles.sql",
    "TO mycloud_app, mycloud_worker, mycloud_migrator;",
    "TO mycloud_app, mycloud_worker, mycloud_quota_worker, mycloud_migrator;",
    "quota worker database connection",
)
replace_once(
    "scripts/bootstrap-db-roles.sql",
    "    'mycloud_worker'\n)",
    "    'mycloud_worker',\n    'mycloud_quota_worker'\n)",
    "quota worker role verification list",
)

replace_once(
    "scripts/transfer-db-ownership.sql",
    "FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_migrator;",
    "FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker, mycloud_migrator;",
    "quota worker database privilege reset",
)
replace_once(
    "scripts/transfer-db-ownership.sql",
    "TO mycloud_app, mycloud_worker, mycloud_migrator;",
    "TO mycloud_app, mycloud_worker, mycloud_quota_worker, mycloud_migrator;",
    "quota worker database connect",
)
replace_once(
    "scripts/transfer-db-ownership.sql",
    "REVOKE CREATE ON SCHEMA\n    audit, iam, identity, platform, tenancy, app_private\nFROM PUBLIC, mycloud_app, mycloud_worker, mycloud_rls;",
    "REVOKE CREATE ON SCHEMA\n    audit, iam, identity, platform, tenancy, app_private, quotas\nFROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker, mycloud_rls;",
    "quota worker cannot create in application schemas",
)
replace_once(
    "scripts/transfer-db-ownership.sql",
    "REVOKE CREATE ON SCHEMA public\nFROM PUBLIC, mycloud_app, mycloud_worker;",
    "REVOKE CREATE ON SCHEMA public\nFROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker;",
    "quota worker public schema create revocation",
)
replace_once(
    "scripts/transfer-db-ownership.sql",
    "REVOKE ALL ON FUNCTION\n    app_private.has_organization_permission(uuid, text),\n    app_private.has_project_permission(uuid, uuid, text)\nFROM PUBLIC, mycloud_app, mycloud_worker;",
    "REVOKE ALL ON FUNCTION\n    app_private.has_organization_permission(uuid, text),\n    app_private.has_project_permission(uuid, uuid, text)\nFROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker;",
    "quota worker cannot invoke low-level RLS helpers",
)
replace_once(
    "scripts/transfer-db-ownership.sql",
    "REVOKE ALL ON FUNCTION audit.reject_event_mutation()\nFROM PUBLIC, mycloud_app, mycloud_worker;",
    "REVOKE ALL ON FUNCTION audit.reject_event_mutation()\nFROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker;",
    "quota worker audit trigger revocation",
)
add_once(
    "scripts/transfer-db-ownership.sql",
    "    IF NOT EXISTS (\n        SELECT 1\n        FROM pg_roles\n        WHERE rolname = 'mycloud_rls'\n          AND rolcanlogin = FALSE\n          AND rolsuper = FALSE\n          AND rolcreaterole = FALSE\n          AND rolcreatedb = FALSE\n          AND rolbypassrls = TRUE\n    ) THEN\n        RAISE EXCEPTION 'mycloud_rls must remain NOLOGIN, non-superuser and BYPASSRLS';\n    END IF;\n",
    "    IF NOT EXISTS (\n        SELECT 1\n        FROM pg_roles\n        WHERE rolname = 'mycloud_quota_worker'\n          AND rolcanlogin = TRUE\n          AND rolinherit = FALSE\n          AND rolsuper = FALSE\n          AND rolcreaterole = FALSE\n          AND rolcreatedb = FALSE\n          AND rolreplication = FALSE\n          AND rolbypassrls = FALSE\n    ) THEN\n        RAISE EXCEPTION 'mycloud_quota_worker must remain a NOINHERIT least-privilege login';\n    END IF;\n",
    "quota worker role safety assertion",
)
replace_once(
    "scripts/transfer-db-ownership.sql",
    "OR pg_has_role('mycloud_worker', 'mycloud_rls', 'SET') THEN",
    "OR pg_has_role('mycloud_worker', 'mycloud_rls', 'SET')\n       OR pg_has_role('mycloud_quota_worker', 'mycloud_rls', 'SET') THEN",
    "quota worker RLS role-switch assertion",
)
add_once(
    "scripts/transfer-db-ownership.sql",
    "    IF has_table_privilege('mycloud_worker', 'tenancy.organizations', 'SELECT') THEN\n        RAISE EXCEPTION 'mycloud_worker must not directly SELECT organizations';\n    END IF;\n",
    "    IF has_table_privilege('mycloud_quota_worker', 'quotas.reservation_groups', 'SELECT')\n       OR has_table_privilege('mycloud_quota_worker', 'quotas.reservation_groups', 'INSERT')\n       OR has_table_privilege('mycloud_quota_worker', 'quotas.reservation_groups', 'UPDATE')\n       OR has_table_privilege('mycloud_quota_worker', 'quotas.reservation_groups', 'DELETE')\n       OR has_table_privilege('mycloud_worker', 'quotas.reservation_groups', 'SELECT')\n       OR has_table_privilege('mycloud_worker', 'quotas.reservation_groups', 'UPDATE') THEN\n        RAISE EXCEPTION 'Quota and outbox worker roles must not directly access quota tables';\n    END IF;\n",
    "quota worker no direct quota table access assertion",
)

# Bootstrap a new environment with independent quota-worker credentials.
add_once(
    "scripts/bootstrap-env.sh",
    'MYCLOUD_WORKER_DB_PASSWORD="$(openssl rand -hex 32)"\n',
    'MYCLOUD_QUOTA_WORKER_DB_PASSWORD="$(openssl rand -hex 32)"\n',
    "quota worker password generation",
)
add_once(
    "scripts/bootstrap-env.sh",
    'OUTBOX_DATABASE_URL=postgres://mycloud_worker:${MYCLOUD_WORKER_DB_PASSWORD}@127.0.0.1:54329/mycloud?sslmode=disable\n',
    'QUOTA_WORKER_DATABASE_URL=postgres://mycloud_quota_worker:${MYCLOUD_QUOTA_WORKER_DB_PASSWORD}@127.0.0.1:54329/mycloud?sslmode=disable\n',
    "quota worker database URL generation",
)
add_once(
    "scripts/bootstrap-env.sh",
    'MYCLOUD_WORKER_DB_PASSWORD=${MYCLOUD_WORKER_DB_PASSWORD}\n',
    'MYCLOUD_QUOTA_WORKER_DB_PASSWORD=${MYCLOUD_QUOTA_WORKER_DB_PASSWORD}\n',
    "quota worker password persistence",
)

# Generated local .env gets explicit, conservative worker defaults.
add_once(
    "scripts/bootstrap-env.sh",
    "DB_MAX_CONNS=20\n",
    "QUOTA_EXPIRY_POLL_INTERVAL=15s\nQUOTA_EXPIRY_BATCH_SIZE=250\n",
    "QUOTA_EXPIRY_POLL_INTERVAL",
)

# README status entry goes before prerequisites to keep the phase history together.
add_once(
    "README.md",
    "## Local prerequisites\n",
    "- **Phase 1.6:** Bounded background expiry of stale reservations through a dedicated worker database role; no VM provisioning or live metering is included.\n\n",
    "Phase 1.6",
)

# Example configuration is optional because the worker has safe defaults.
env_example = ROOT / ".env.example"
if env_example.exists():
    env_text = env_example.read_text(encoding="utf-8")
    if "QUOTA_WORKER_DATABASE_URL" not in env_text:
        env_text = env_text.replace(
            "OUTBOX_DATABASE_URL=postgres://mycloud_worker:replace-me@127.0.0.1:54329/mycloud?sslmode=disable\n",
            "OUTBOX_DATABASE_URL=postgres://mycloud_worker:replace-me@127.0.0.1:54329/mycloud?sslmode=disable\n"
            "QUOTA_WORKER_DATABASE_URL=postgres://mycloud_quota_worker:replace-me@127.0.0.1:54329/mycloud?sslmode=disable\n",
            1,
        )
        env_text = env_text.replace(
            "MYCLOUD_WORKER_DB_PASSWORD=replace-me\n",
            "MYCLOUD_WORKER_DB_PASSWORD=replace-me\nMYCLOUD_QUOTA_WORKER_DB_PASSWORD=replace-me\n",
            1,
        )
    if "QUOTA_EXPIRY_POLL_INTERVAL" not in env_text:
        env_text = env_text.rstrip() + "\n\n# Reservation expiry worker (uses QUOTA_WORKER_DATABASE_URL / mycloud_quota_worker).\n"
        env_text += "QUOTA_EXPIRY_POLL_INTERVAL=15s\nQUOTA_EXPIRY_BATCH_SIZE=250\n"
        env_example.write_text(env_text, encoding="utf-8")
        print("Patched: .env.example")
    else:
        env_example.write_text(env_text, encoding="utf-8")
        print("Already present: .env.example quota expiry settings")

print("Phase 1.6 overlay source patches applied.")
