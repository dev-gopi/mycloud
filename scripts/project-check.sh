#!/usr/bin/env bash
set -Eeuo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

printf '\n== Tooling ==\n'
command -v go >/dev/null && go version || true
command -v docker >/dev/null && docker --version || true
docker compose version || true

printf '\n== Go checks ==\n'
go test ./...
go vet ./...

printf '\n== Compose validation ==\n'
docker compose config --quiet

printf '\nAll available static checks passed.\n'
