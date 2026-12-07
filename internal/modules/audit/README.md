# Audit history

**Status:** Provides a tenant-scoped read API and a normalized, read-only view over the existing append-only IAM audit stream (`audit.events`) and resource lifecycle stream (`inventory.lifecycle_events`). The streams remain owned by their source modules; this package does not rewrite or duplicate their rows.

## API

`GET /api/v1/organizations/{organizationID}/audit-events` requires the organization permission `audit.events.read`. Supported query parameters are `actor_user_id`, `target_user_id`, exact `action`, RFC3339 `from`/`to`, `page_size` (1–100), and opaque `page_token`. Pagination uses a descending `(occurred_at, event_id)` keyset cursor.

The response normalizes source, organization, project/resource IDs, actor/target, action, metadata and event time. Inventory rows appear as `resource.lifecycle.<to_status>`. Metadata must never contain invitation tokens, passwords, bearer tokens, private keys or other secrets.

## IAM

The built-in `security_auditor` organization role is read-only and can list organization projects and audit history. Only the immutable organization root/owner can grant that role; organization admins cannot. Owners and admins can read audit history. Other members do not receive the permission by default.

## Scope and limitations

This is a unified query projection, not yet a single cross-domain write table. It currently combines IAM membership/invitation/organization events with resource lifecycle events. Quota, metering, compute-host, identity-provider and future network/storage events are not yet projected unless their owning modules add compatible append-only sources. Correlation IDs, exports, retention policy and archive tiers remain future work.
