-- +goose Up

-- Durable, append-only operation history for customer-visible provisioning jobs.
-- This records state changes after this migration and a baseline snapshot of jobs
-- that already existed when the migration was applied.
-- +goose StatementBegin
DO $$
BEGIN
    IF current_user <> 'mycloud_owner' THEN
        RAISE EXCEPTION 'Migration 00020 must run as mycloud_owner (current_user=%)', current_user;
    END IF;
END;
$$;
-- +goose StatementEnd

ALTER TABLE inventory.provisioning_jobs
    ADD CONSTRAINT uq_provisioning_job_event_scope UNIQUE (id, organization_id, project_id, resource_id);

CREATE TABLE inventory.provisioning_job_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID NOT NULL,
    project_id UUID NOT NULL,
    provisioning_job_id UUID NOT NULL,
    resource_id UUID NOT NULL,
    event_type TEXT NOT NULL,
    status TEXT NOT NULL,
    attempt_count INTEGER NOT NULL,
    error_message TEXT,
    available_at TIMESTAMPTZ NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    CONSTRAINT fk_provisioning_job_event_job
        FOREIGN KEY (provisioning_job_id, organization_id, project_id, resource_id)
        REFERENCES inventory.provisioning_jobs(id, organization_id, project_id, resource_id)
        ON DELETE CASCADE,
    CONSTRAINT ck_provisioning_job_event_type CHECK (event_type IN (
        'queued', 'attempt_started', 'retry_scheduled', 'operation_succeeded',
        'dead_lettered', 'retry_requested', 'baseline_snapshot'
    )),
    CONSTRAINT ck_provisioning_job_event_status CHECK (status IN (
        'queued', 'running', 'retrying', 'succeeded', 'dead_letter'
    )),
    CONSTRAINT ck_provisioning_job_event_attempt CHECK (attempt_count >= 0),
    CONSTRAINT ck_provisioning_job_event_error CHECK (error_message IS NULL OR length(error_message) <= 512)
);

CREATE INDEX idx_provisioning_job_events_job
    ON inventory.provisioning_job_events(organization_id, project_id, provisioning_job_id, occurred_at DESC, id DESC);
CREATE INDEX idx_provisioning_job_events_project
    ON inventory.provisioning_job_events(organization_id, project_id, occurred_at DESC, id DESC);

ALTER TABLE inventory.provisioning_job_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE inventory.provisioning_job_events FORCE ROW LEVEL SECURITY;
CREATE POLICY provisioning_job_events_owner ON inventory.provisioning_job_events
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
CREATE POLICY provisioning_job_events_select ON inventory.provisioning_job_events
    FOR SELECT TO mycloud_app
    USING (app_private.can_read_inventory_resource(organization_id, project_id));

REVOKE ALL ON inventory.provisioning_job_events FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker;
GRANT SELECT ON inventory.provisioning_job_events TO mycloud_app;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION inventory.capture_provisioning_job_event()
RETURNS TRIGGER
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
DECLARE
    v_event_type TEXT;
BEGIN
    IF TG_OP = 'INSERT' THEN
        v_event_type := 'queued';
    ELSIF NEW.attempt_count > OLD.attempt_count THEN
        v_event_type := 'attempt_started';
    ELSIF NEW.status IS DISTINCT FROM OLD.status THEN
        v_event_type := CASE NEW.status
            WHEN 'retrying' THEN 'retry_scheduled'
            WHEN 'succeeded' THEN 'operation_succeeded'
            WHEN 'dead_letter' THEN 'dead_lettered'
            WHEN 'queued' THEN 'retry_requested'
            WHEN 'running' THEN 'attempt_started'
            ELSE NULL
        END;
    END IF;

    IF v_event_type IS NOT NULL THEN
        INSERT INTO inventory.provisioning_job_events (
            organization_id, project_id, provisioning_job_id, resource_id,
            event_type, status, attempt_count, error_message, available_at
        ) VALUES (
            NEW.organization_id, NEW.project_id, NEW.id, NEW.resource_id,
            v_event_type, NEW.status, NEW.attempt_count, NEW.last_error, NEW.available_at
        );
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

ALTER FUNCTION inventory.capture_provisioning_job_event() OWNER TO mycloud_owner;
REVOKE ALL ON FUNCTION inventory.capture_provisioning_job_event() FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker;

CREATE TRIGGER provisioning_job_history_after_change
AFTER INSERT OR UPDATE ON inventory.provisioning_jobs
FOR EACH ROW EXECUTE FUNCTION inventory.capture_provisioning_job_event();

-- Preserve a starting point for jobs created before operation history existed.
INSERT INTO inventory.provisioning_job_events (
    organization_id, project_id, provisioning_job_id, resource_id,
    event_type, status, attempt_count, error_message, available_at, occurred_at
)
SELECT organization_id, project_id, id, resource_id,
       'baseline_snapshot', status, attempt_count, last_error, available_at, created_at
FROM inventory.provisioning_jobs;

-- +goose Down
DROP TRIGGER IF EXISTS provisioning_job_history_after_change ON inventory.provisioning_jobs;
DROP FUNCTION IF EXISTS inventory.capture_provisioning_job_event();
DROP TABLE IF EXISTS inventory.provisioning_job_events;
ALTER TABLE inventory.provisioning_jobs DROP CONSTRAINT IF EXISTS uq_provisioning_job_event_scope;
