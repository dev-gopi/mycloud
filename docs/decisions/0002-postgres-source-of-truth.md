# ADR 0002: PostgreSQL as control-plane source of truth

- Status: Accepted
- Date: 2026-12-03

## Decision

PostgreSQL stores authoritative resource intent, ownership, quotas, operations and audit metadata. Redis is a cache/ephemeral coordination aid, never the sole source of truth for cloud resource state. RabbitMQ transports work but is not the authoritative resource inventory.

## Consequences

Provisioning requests must atomically persist resource intent, operation metadata and an outbox event before a broker publisher sends work. Consumers must be idempotent because message delivery may be duplicated.
