#!/usr/bin/env bash
set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

require_cmd() {
  command -v "$1" >/dev/null 2>&1 || {
    echo "Required command not found: $1" >&2
    exit 1
  }
}

require_cmd go
require_cmd gofmt
require_cmd python3

printf '\n== Tooling ==\n'
go version
python3 --version
if command -v docker >/dev/null 2>&1; then
  docker --version
  docker compose version
else
  echo "Docker is not installed; Compose validation will be skipped."
fi

printf '\n== OpenAPI and router contract ==\n'
python3 scripts/check-openapi-routes.py

printf '\n== Go formatting ==\n'
mapfile -t go_files < <(find cmd internal -type f -name '*.go' -print | sort)
if ((${#go_files[@]})); then
  unformatted="$(gofmt -l "${go_files[@]}")"
  if [[ -n "$unformatted" ]]; then
    echo "Go files need formatting:" >&2
    printf '%s\n' "$unformatted" >&2
    exit 1
  fi
fi
echo "Go formatting is clean."

if command -v node >/dev/null 2>&1; then
  printf '\n== Browser console JavaScript ==\n'
  node --check internal/app/console/assets/console.js
else
  echo "Node.js is not installed; browser JavaScript syntax check was skipped."
fi

printf '\n== Go tests ==\n'
go test ./...

printf '\n== Go static analysis ==\n'
go vet ./...

if command -v docker >/dev/null 2>&1; then
  printf '\n== Compose validation ==\n'
  docker compose config --quiet
fi

printf '\nAll available project checks passed.\n'
