# Phase 1.8 patch notes

- Adds `internal/modules/inventory` and project resource lifecycle APIs.
- Adds migration `00014_resource_inventory_lifecycle.sql`.
- Adds `inventory.resources.*` project permissions.
- Adds forced RLS and restricted runtime table privileges.
- Adds quota reservation/commit/release orchestration to resource lifecycle.
- Extends OpenAPI and platform documentation.
- Existing `NewRouter` and `NewRouterWithMetering` signatures remain compatible.
