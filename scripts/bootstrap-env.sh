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
KEYCLOAK_DB_PASSWORD="$(openssl rand -hex 32)"
REDIS_PASSWORD="$(openssl rand -hex 32)"
RABBITMQ_PASSWORD="$(openssl rand -hex 32)"
KC_BOOTSTRAP_ADMIN_PASSWORD="$(openssl rand -hex 24)"

cat > .env <<EOF
# LOCAL DEVELOPMENT ONLY. Never commit this file or reuse these secrets in production.
APP_ENV=development
HTTP_ADDR=127.0.0.1:8080
LOG_LEVEL=info
DATABASE_URL=postgres://mycloud_app:${MYCLOUD_DB_PASSWORD}@127.0.0.1:54329/mycloud?sslmode=disable
DB_MAX_CONNS=20

POSTGRES_ADMIN_PASSWORD=${POSTGRES_ADMIN_PASSWORD}
MYCLOUD_DB_PASSWORD=${MYCLOUD_DB_PASSWORD}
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
