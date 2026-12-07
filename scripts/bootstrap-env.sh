#!/usr/bin/env bash
set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

if [[ -e .env ]]; then
  echo ".env already exists; leaving it unchanged."
  exit 0
fi

command -v openssl >/dev/null 2>&1 || {
  echo "OpenSSL is required to generate local secrets." >&2
  exit 1
}

umask 077
POSTGRES_ADMIN_PASSWORD="$(openssl rand -hex 32)"
MYCLOUD_DB_PASSWORD="$(openssl rand -hex 32)"
MYCLOUD_QUOTA_WORKER_DB_PASSWORD="$(openssl rand -hex 32)"
MYCLOUD_WORKER_DB_PASSWORD="$(openssl rand -hex 32)"
MYCLOUD_MIGRATOR_DB_PASSWORD="$(openssl rand -hex 32)"
KEYCLOAK_DB_PASSWORD="$(openssl rand -hex 32)"
REDIS_PASSWORD="$(openssl rand -hex 32)"
RABBITMQ_PASSWORD="$(openssl rand -hex 32)"
KC_BOOTSTRAP_ADMIN_PASSWORD="$(openssl rand -hex 24)"
INVITATION_ENCRYPTION_KEY="$(openssl rand -base64 32 | tr -d '\n')"

cat > .env <<EOF
# LOCAL DEVELOPMENT ONLY. Never commit this file or reuse these secrets in production.
APP_ENV=development
HTTP_ADDR=127.0.0.1:8080
LOG_LEVEL=info
DATABASE_URL=postgres://mycloud_app:${MYCLOUD_DB_PASSWORD}@127.0.0.1:54329/mycloud?sslmode=disable
QUOTA_WORKER_DATABASE_URL=postgres://mycloud_quota_worker:${MYCLOUD_QUOTA_WORKER_DB_PASSWORD}@127.0.0.1:54329/mycloud?sslmode=disable
OUTBOX_DATABASE_URL=postgres://mycloud_worker:${MYCLOUD_WORKER_DB_PASSWORD}@127.0.0.1:54329/mycloud?sslmode=disable
MIGRATION_DATABASE_URL='postgres://mycloud_migrator:${MYCLOUD_MIGRATOR_DB_PASSWORD}@127.0.0.1:54329/mycloud?sslmode=disable&options=-c%20role%3Dmycloud_owner'
QUOTA_EXPIRY_POLL_INTERVAL=15s
QUOTA_EXPIRY_BATCH_SIZE=250
DB_MAX_CONNS=20
OIDC_ISSUER_URL=http://127.0.0.1:18081/realms/mycloud
OIDC_AUDIENCE=mycloud-api
OIDC_ALLOWED_CLIENT_IDS=mycloud-web
OIDC_CLIENT_ID=mycloud-web
INVITATION_ENCRYPTION_KEY=${INVITATION_ENCRYPTION_KEY}
INVITATION_ENCRYPTION_KEY_ID=local-v1
PUBLIC_APP_URL=http://127.0.0.1:8080
SMTP_ADDR=127.0.0.1:1025
SMTP_FROM=no-reply@mycloud.local
SMTP_ALLOW_INSECURE=true
SMTP_REQUIRE_STARTTLS=false
PROVISIONING_ENABLE_MOCK=false
LIBVIRT_AGENT_ENABLED=false
LIBVIRT_DYNAMIC_PLACEMENT_ENABLED=false
MYCLOUD_START_HOST_AGENT=false

POSTGRES_ADMIN_PASSWORD=${POSTGRES_ADMIN_PASSWORD}
MYCLOUD_DB_PASSWORD=${MYCLOUD_DB_PASSWORD}
MYCLOUD_QUOTA_WORKER_DB_PASSWORD=${MYCLOUD_QUOTA_WORKER_DB_PASSWORD}
MYCLOUD_WORKER_DB_PASSWORD=${MYCLOUD_WORKER_DB_PASSWORD}
MYCLOUD_MIGRATOR_DB_PASSWORD=${MYCLOUD_MIGRATOR_DB_PASSWORD}
KEYCLOAK_DB_PASSWORD=${KEYCLOAK_DB_PASSWORD}
REDIS_PASSWORD=${REDIS_PASSWORD}
RABBITMQ_USER=mycloud
RABBITMQ_PASSWORD=${RABBITMQ_PASSWORD}
RABBITMQ_VHOST=mycloud

KC_BOOTSTRAP_ADMIN_USERNAME=admin
KC_BOOTSTRAP_ADMIN_PASSWORD=${KC_BOOTSTRAP_ADMIN_PASSWORD}
EOF

chmod 600 .env
echo "Created .env with random local-development credentials (mode 0600)."
echo "Do not commit .env."
