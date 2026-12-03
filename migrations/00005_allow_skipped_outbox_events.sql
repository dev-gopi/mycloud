-- +goose Up

-- A queued invitation event may become obsolete when an invitation is revoked,
-- accepted, expired, or resent (token rotation) before the mail worker sends it.
-- Record this as skipped rather than misclassifying it as delivered or failed.
ALTER TABLE platform.outbox_events
    DROP CONSTRAINT IF EXISTS outbox_events_status_check;

ALTER TABLE platform.outbox_events
    ADD CONSTRAINT ck_outbox_events_status
    CHECK (status IN ('pending', 'processing', 'delivered', 'dead', 'skipped'));

-- +goose Down
ALTER TABLE platform.outbox_events
    DROP CONSTRAINT IF EXISTS ck_outbox_events_status;

-- Existing skipped rows must be resolved before rolling back this migration.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM platform.outbox_events WHERE status = 'skipped') THEN
        RAISE EXCEPTION 'Cannot roll back: skipped outbox events exist';
    END IF;
END $$;

ALTER TABLE platform.outbox_events
    ADD CONSTRAINT outbox_events_status_check
    CHECK (status IN ('pending', 'processing', 'delivered', 'dead'));
