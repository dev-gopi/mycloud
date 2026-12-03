#!/usr/bin/env bash
set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# This root-level executable is a local `go build` artifact. Runtime images
# are built from Dockerfile and do not depend on this file.
rm -f -- "$ROOT_DIR/outbox-worker"

# Remove Python bytecode/cache directories from all project scripts.
find "$ROOT_DIR" -type d -name '__pycache__' -prune -exec rm -rf -- {} +
find "$ROOT_DIR" -type f \( -name '*.pyc' -o -name '*.pyo' \) -delete

echo "Removed generated worker binary and Python bytecode caches."
