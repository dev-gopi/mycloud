#!/usr/bin/env bash
set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

if [[ ! -f .env ]]; then
    echo ".env is missing. Run ./scripts/bootstrap-env.sh first." >&2
    exit 1
fi

set -a
source ./.env
set +a

# Keep the quota expiry process separate from the invitation outbox process.
# Existing Resource quotas installations get a fresh password and a matching URL.
if [[ -n "${MYCLOUD_QUOTA_WORKER_DB_PASSWORD:-}" && -n "${QUOTA_WORKER_DATABASE_URL:-}" ]]; then
    exit 0
fi

command -v openssl >/dev/null 2>&1 || { echo "OpenSSL is required to generate the quota worker password" >&2; exit 1; }
command -v python3 >/dev/null 2>&1 || { echo "Python 3 is required to construct QUOTA_WORKER_DATABASE_URL" >&2; exit 1; }

password="${MYCLOUD_QUOTA_WORKER_DB_PASSWORD:-}"
if [[ -z "$password" ]]; then
    password="$(openssl rand -hex 32)"
fi

base_url="${OUTBOX_DATABASE_URL:-}"
if [[ -z "$base_url" ]]; then
    echo "OUTBOX_DATABASE_URL is required to derive QUOTA_WORKER_DATABASE_URL" >&2
    exit 1
fi
worker_url="$(python3 - "$base_url" "$password" <<'PY'
import sys
from urllib.parse import quote, urlsplit, urlunsplit

base_url, password = sys.argv[1], sys.argv[2]
parts = urlsplit(base_url)
if not parts.scheme or not parts.hostname:
    raise SystemExit("OUTBOX_DATABASE_URL must be a valid PostgreSQL URL with a host")
host = parts.hostname
if ":" in host and not host.startswith("["):
    host = f"[{host}]"
if parts.port:
    host = f"{host}:{parts.port}"
netloc = f"mycloud_quota_worker:{quote(password, safe='')}@{host}"
print(urlunsplit((parts.scheme, netloc, parts.path, parts.query, parts.fragment)))
PY
)"

python3 - .env "$password" "$worker_url" <<'PY'
import os
import shlex
import sys
from pathlib import Path

path = Path(sys.argv[1])
values = {
    "MYCLOUD_QUOTA_WORKER_DB_PASSWORD": sys.argv[2],
    "QUOTA_WORKER_DATABASE_URL": sys.argv[3],
}
lines = path.read_text(encoding="utf-8").splitlines()
lines = [line for line in lines if not any(line.startswith(key + "=") for key in values)]
lines.extend(f"{key}={shlex.quote(value)}" for key, value in values.items())
path.write_text("\n".join(lines).rstrip() + "\n", encoding="utf-8")
os.chmod(path, 0o600)
PY

echo "Added a separate mycloud_quota_worker login and QUOTA_WORKER_DATABASE_URL to .env."
