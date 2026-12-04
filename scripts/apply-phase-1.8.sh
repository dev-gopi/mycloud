#!/usr/bin/env bash
set -Eeuo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"
[[ -f migrations/00014_resource_inventory_lifecycle.sql ]] || { echo "Phase 1.8 migration is missing" >&2; exit 1; }
[[ -f internal/modules/inventory/repository.go ]] || { echo "Phase 1.8 inventory module is missing" >&2; exit 1; }
[[ -f .env ]] || { echo "Run ./scripts/bootstrap-env.sh first" >&2; exit 1; }

echo "Applying MyCloud Phase 1.8: resource inventory and lifecycle"
echo "This is an additive migration. Back up PostgreSQL before applying it."
./scripts/apply-platform.sh

echo "Phase 1.8 installation and verification completed."
