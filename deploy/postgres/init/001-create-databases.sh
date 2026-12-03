#!/usr/bin/env bash
set -Eeuo pipefail

: "${MYCLOUD_DB_PASSWORD:?MYCLOUD_DB_PASSWORD is required}"
: "${KEYCLOAK_DB_PASSWORD:?KEYCLOAK_DB_PASSWORD is required}"

psql \
  --username "$POSTGRES_USER" \
  --dbname "$POSTGRES_DB" \
  --set=ON_ERROR_STOP=1 \
  --set=app_password="$MYCLOUD_DB_PASSWORD" \
  --set=keycloak_password="$KEYCLOAK_DB_PASSWORD" <<'SQL'
CREATE ROLE mycloud_app LOGIN PASSWORD :'app_password';
CREATE DATABASE mycloud OWNER mycloud_app;

CREATE ROLE keycloak_app LOGIN PASSWORD :'keycloak_password';
CREATE DATABASE keycloak OWNER keycloak_app;
SQL
