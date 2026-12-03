-- +goose Up

-- Transactional outbox. Invitation tokens are encrypted before being written
-- here; plaintext invitation tokens must never be stored in PostgreSQL.
CREATE TABLE platform.outbox_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_type TEXT NOT NULL,
    aggregate_type TEXT NOT NULL,
    aggregate_id UUID NOT NULL,
    dedupe_key TEXT NOT NULL,
    payload JSONB NOT NULL,
    secret_ciphertext BYTEA,
    secret_key_id TEXT,
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'processing', 'delivered', 'dead')),
    attempt_count INTEGER NOT NULL DEFAULT 0
        CHECK (attempt_count >= 0),
    max_attempts INTEGER NOT NULL DEFAULT 12
        CHECK (max_attempts BETWEEN 1 AND 100),
    available_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    locked_at TIMESTAMPTZ,
    locked_by TEXT,
    delivered_at TIMESTAMPTZ,
    last_error TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT uq_outbox_dedupe_key UNIQUE (dedupe_key),
    CONSTRAINT ck_outbox_payload_object CHECK (jsonb_typeof(payload) = 'object'),
    CONSTRAINT ck_outbox_secret_pair CHECK (
        (secret_ciphertext IS NULL AND secret_key_id IS NULL)
        OR
        (secret_ciphertext IS NOT NULL AND secret_key_id IS NOT NULL)
    ),
    CONSTRAINT ck_outbox_lease_state CHECK (
        (status = 'processing' AND locked_at IS NOT NULL AND locked_by IS NOT NULL)
        OR
        (status <> 'processing' AND locked_at IS NULL AND locked_by IS NULL)
    ),
    CONSTRAINT ck_outbox_delivered_state CHECK (
        (status = 'delivered' AND delivered_at IS NOT NULL)
        OR
        (status <> 'delivered' AND delivered_at IS NULL)
    )
);

CREATE INDEX idx_outbox_pending_available
    ON platform.outbox_events (available_at, created_at, id)
    WHERE status = 'pending';

CREATE INDEX idx_outbox_processing_lease
    ON platform.outbox_events (locked_at, id)
    WHERE status = 'processing';

CREATE INDEX idx_outbox_aggregate
    ON platform.outbox_events (aggregate_type, aggregate_id, created_at DESC);

-- One row per actor/action bucket keeps storage bounded. Counters are shared
-- by all API replicas because PostgreSQL performs the increment atomically.
CREATE TABLE platform.rate_limit_buckets (
    bucket_key TEXT PRIMARY KEY,
    window_start TIMESTAMPTZ NOT NULL,
    request_count INTEGER NOT NULL CHECK (request_count >= 1),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_rate_limit_bucket_key_length
        CHECK (char_length(bucket_key) BETWEEN 1 AND 200)
);

-- +goose Down
DROP TABLE IF EXISTS platform.rate_limit_buckets;
DROP TABLE IF EXISTS platform.outbox_events;
