-- +goose Up

CREATE SCHEMA IF NOT EXISTS audit;

CREATE TABLE audit.events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    -- These are immutable identity snapshots, intentionally not foreign keys.
    -- Audit history must survive organization/user deletion and must not prevent
    -- integration-test fixture cleanup or future account-retention workflows.
    organization_id UUID NOT NULL,
    actor_user_id UUID NOT NULL,
    target_user_id UUID NOT NULL,
    action TEXT NOT NULL CHECK (action IN (
        'organization.member.role_changed',
        'organization.member.suspended',
        'organization.member.reactivated',
        'organization.member.removed'
    )),
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_audit_events_org_time
    ON audit.events (organization_id, occurred_at DESC, id DESC);

CREATE INDEX idx_audit_events_target_time
    ON audit.events (target_user_id, occurred_at DESC);

CREATE INDEX idx_audit_events_actor_time
    ON audit.events (actor_user_id, occurred_at DESC);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION audit.reject_event_mutation()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    RAISE EXCEPTION 'audit.events is append-only';
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER trg_audit_events_append_only
BEFORE UPDATE OR DELETE ON audit.events
FOR EACH ROW EXECUTE FUNCTION audit.reject_event_mutation();

CREATE TRIGGER trg_audit_events_no_truncate
BEFORE TRUNCATE ON audit.events
FOR EACH STATEMENT EXECUTE FUNCTION audit.reject_event_mutation();

-- +goose Down

DROP TRIGGER IF EXISTS trg_audit_events_no_truncate ON audit.events;
DROP TRIGGER IF EXISTS trg_audit_events_append_only ON audit.events;
DROP TABLE IF EXISTS audit.events;
DROP FUNCTION IF EXISTS audit.reject_event_mutation();
