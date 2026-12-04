-- +goose Up

-- Phase 1.7: immutable resource usage ingestion, hourly aggregation and
-- reconciliation against the reservation-backed quota allocation ledger.
-- Migrations must execute with current_user = mycloud_owner.
-- +goose StatementBegin
DO $$
BEGIN
    IF current_user <> 'mycloud_owner' THEN
        RAISE EXCEPTION
            'Migration 00013 must run as mycloud_owner (current_user=%)',
            current_user;
    END IF;
END;
$$;
-- +goose StatementEnd

CREATE SCHEMA IF NOT EXISTS metering;
REVOKE ALL ON SCHEMA metering FROM PUBLIC;
GRANT USAGE ON SCHEMA metering TO mycloud_app;

CREATE TABLE metering.metric_catalog (
    metric_key TEXT PRIMARY KEY,
    unit TEXT NOT NULL,
    measurement_type TEXT NOT NULL
        CHECK (measurement_type IN ('gauge', 'counter')),
    quota_resource_key TEXT
        REFERENCES quotas.resource_catalog(resource_key) ON DELETE RESTRICT,
    description TEXT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    CONSTRAINT ck_metering_metric_key
        CHECK (metric_key ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$'),
    CONSTRAINT ck_metering_metric_unit
        CHECK (length(unit) BETWEEN 1 AND 32),
    CONSTRAINT ck_metering_metric_quota_mapping CHECK (
        (measurement_type = 'gauge' AND quota_resource_key IS NOT NULL)
        OR
        (measurement_type = 'counter' AND quota_resource_key IS NULL)
    ),
    CONSTRAINT uq_metering_metric_type UNIQUE (metric_key, measurement_type)
);

-- Gauge metrics use the same unit and key as quota resources. The latest
-- value per source is projected into current_usage and can be reconciled with
-- quotas.usage.allocated without mutating that admission-control ledger.
INSERT INTO metering.metric_catalog
    (metric_key, unit, measurement_type, quota_resource_key, description)
SELECT resource_key, unit, 'gauge', resource_key,
       'Latest observed provisioned quantity for ' || description
FROM quotas.resource_catalog
ON CONFLICT (metric_key) DO UPDATE
SET unit = EXCLUDED.unit,
    measurement_type = EXCLUDED.measurement_type,
    quota_resource_key = EXCLUDED.quota_resource_key,
    description = EXCLUDED.description;

-- Counter metrics are additive consumption measurements. Each event quantity
-- represents usage accumulated over [period_start, period_end); hourly buckets
-- are assigned by period_end in UTC. This is not a price or currency ledger.
INSERT INTO metering.metric_catalog
    (metric_key, unit, measurement_type, quota_resource_key, description)
VALUES
    ('compute.instance_seconds', 'instance-second', 'counter', NULL, 'VM instance runtime accumulated over an interval'),
    ('compute.vcpu_seconds', 'vCPU-second', 'counter', NULL, 'Allocated vCPU runtime accumulated over an interval'),
    ('compute.memory_mib_seconds', 'MiB-second', 'counter', NULL, 'Allocated memory runtime accumulated over an interval'),
    ('storage.gibibyte_seconds', 'GiB-second', 'counter', NULL, 'Provisioned block storage capacity-time accumulated over an interval'),
    ('network.egress_bytes', 'byte', 'counter', NULL, 'Network egress bytes transferred over an interval')
ON CONFLICT (metric_key) DO UPDATE
SET unit = EXCLUDED.unit,
    measurement_type = EXCLUDED.measurement_type,
    quota_resource_key = EXCLUDED.quota_resource_key,
    description = EXCLUDED.description;

CREATE UNIQUE INDEX uq_metering_metric_quota_resource
    ON metering.metric_catalog (quota_resource_key)
    WHERE quota_resource_key IS NOT NULL;

-- A stable helper lets the CHECK constraint enforce the same top-level
-- metadata property cap as the HTTP/API validation without a volatile expression.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION metering.metadata_property_count(input_metadata JSONB)
RETURNS INTEGER
LANGUAGE sql
IMMUTABLE
STRICT
PARALLEL SAFE
SET search_path = pg_catalog
AS $$
    SELECT CASE
        WHEN pg_catalog.jsonb_typeof(input_metadata) = 'object'
        THEN (SELECT count(*)::integer FROM pg_catalog.jsonb_object_keys(input_metadata))
        ELSE -1
    END;
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION metering.metadata_property_count(JSONB) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION metering.metadata_property_count(JSONB) TO mycloud_app;

CREATE TABLE metering.usage_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID NOT NULL
        REFERENCES tenancy.organizations(id) ON DELETE CASCADE,
    project_id UUID NOT NULL,
    metric_key TEXT NOT NULL,
    measurement_type TEXT NOT NULL,
    source_id VARCHAR(128) NOT NULL,
    source_event_id VARCHAR(128) NOT NULL,
    quantity NUMERIC(24,6) NOT NULL CHECK (quantity >= 0),
    period_start TIMESTAMPTZ NOT NULL,
    period_end TIMESTAMPTZ NOT NULL,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    received_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    CONSTRAINT fk_metering_usage_event_project
        FOREIGN KEY (organization_id, project_id)
        REFERENCES tenancy.projects(organization_id, id) ON DELETE CASCADE,
    CONSTRAINT fk_metering_usage_event_metric
        FOREIGN KEY (metric_key, measurement_type)
        REFERENCES metering.metric_catalog(metric_key, measurement_type) ON DELETE RESTRICT,
    CONSTRAINT ck_metering_source_id
        CHECK (source_id ~ '^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$'),
    CONSTRAINT ck_metering_source_event_id
        CHECK (source_event_id ~ '^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$'),
    CONSTRAINT ck_metering_event_quantity_by_type CHECK (
        (measurement_type = 'gauge' AND quantity >= 0)
        OR (measurement_type = 'counter' AND quantity > 0)
    ),
    CONSTRAINT ck_metering_event_window CHECK (
        (measurement_type = 'gauge' AND period_start = period_end)
        OR
        (measurement_type = 'counter'
            AND period_start < period_end
            AND period_end <= period_start + interval '24 hours')
    ),
    CONSTRAINT ck_metering_event_metadata
        CHECK (jsonb_typeof(metadata) = 'object' AND metering.metadata_property_count(metadata) <= 64 AND pg_column_size(metadata) <= 16384),
    CONSTRAINT uq_metering_usage_event_source
        UNIQUE (organization_id, source_id, source_event_id),
    CONSTRAINT uq_metering_usage_event_projection_fk
        UNIQUE (id, organization_id, project_id, metric_key)
);

CREATE INDEX idx_metering_usage_events_project_metric_time
    ON metering.usage_events
       (organization_id, project_id, metric_key, period_end DESC, id DESC);
CREATE INDEX idx_metering_usage_events_metric_time
    ON metering.usage_events (metric_key, period_end DESC);

-- Hourly projections are updated only by the SECURITY DEFINER insert trigger.
-- Runtime roles receive SELECT only, never direct projection mutation rights.
CREATE TABLE metering.usage_hourly (
    organization_id UUID NOT NULL
        REFERENCES tenancy.organizations(id) ON DELETE CASCADE,
    project_id UUID NOT NULL,
    metric_key TEXT NOT NULL
        REFERENCES metering.metric_catalog(metric_key) ON DELETE RESTRICT,
    bucket_start TIMESTAMPTZ NOT NULL,
    event_count BIGINT NOT NULL CHECK (event_count > 0),
    quantity_total NUMERIC(30,6) NOT NULL CHECK (quantity_total >= 0),
    min_quantity NUMERIC(24,6) NOT NULL CHECK (min_quantity >= 0),
    max_quantity NUMERIC(24,6) NOT NULL CHECK (max_quantity >= min_quantity),
    first_event_at TIMESTAMPTZ NOT NULL,
    last_event_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    PRIMARY KEY (organization_id, project_id, metric_key, bucket_start),
    FOREIGN KEY (organization_id, project_id)
        REFERENCES tenancy.projects(organization_id, id) ON DELETE CASCADE,
    CONSTRAINT ck_metering_hour_bucket_utc CHECK (
        bucket_start = date_trunc('hour', bucket_start AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
    )
);

CREATE INDEX idx_metering_usage_hourly_project_metric
    ON metering.usage_hourly (organization_id, project_id, metric_key, bucket_start DESC);

-- A gauge is a latest-value sample per stable source. Older/out-of-order events
-- remain in the immutable event log but cannot move this projection backwards.
CREATE TABLE metering.current_usage (
    organization_id UUID NOT NULL
        REFERENCES tenancy.organizations(id) ON DELETE CASCADE,
    project_id UUID NOT NULL,
    metric_key TEXT NOT NULL
        REFERENCES metering.metric_catalog(metric_key) ON DELETE RESTRICT,
    source_id VARCHAR(128) NOT NULL,
    event_id UUID NOT NULL,
    quantity NUMERIC(24,6) NOT NULL CHECK (quantity >= 0),
    observed_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    PRIMARY KEY (organization_id, project_id, metric_key, source_id),
    FOREIGN KEY (organization_id, project_id)
        REFERENCES tenancy.projects(organization_id, id) ON DELETE CASCADE,
    FOREIGN KEY (event_id, organization_id, project_id, metric_key)
        REFERENCES metering.usage_events(id, organization_id, project_id, metric_key)
        ON DELETE CASCADE
);

CREATE INDEX idx_metering_current_usage_project_metric
    ON metering.current_usage (organization_id, project_id, metric_key);

-- RLS policy helper: only a project-scoped usage.ingest grant can append data.
-- It is owned by mycloud_owner and calls the restricted IAM helper as a narrow
-- SECURITY DEFINER wrapper, matching the existing quota policy architecture.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_ingest_project_usage(
    target_organization_id UUID,
    target_project_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT target_organization_id = app_private.current_organization_id()
       AND EXISTS (
           SELECT 1
           FROM tenancy.projects p
           WHERE p.organization_id = target_organization_id
             AND p.id = target_project_id
             AND p.status = 'active'
       )
       AND app_private.has_project_permission(
           target_organization_id, target_project_id, 'usage.ingest'
       );
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION app_private.can_ingest_project_usage(UUID, UUID) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_private.can_ingest_project_usage(UUID, UUID) TO mycloud_app;

-- All metering tables are forced through RLS. The owner policy exists only for
-- migrations, the projection trigger and reviewed maintenance operations.
ALTER TABLE metering.usage_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE metering.usage_events FORCE ROW LEVEL SECURITY;
CREATE POLICY metering_events_owner_maintenance ON metering.usage_events
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
CREATE POLICY metering_events_tenant_select ON metering.usage_events
    FOR SELECT TO mycloud_app
    USING (
        organization_id = app_private.current_organization_id()
        AND (
            app_private.can_read_project_usage(organization_id, project_id)
            OR app_private.can_ingest_project_usage(organization_id, project_id)
        )
    );
CREATE POLICY metering_events_tenant_insert ON metering.usage_events
    FOR INSERT TO mycloud_app
    WITH CHECK (
        organization_id = app_private.current_organization_id()
        AND app_private.can_ingest_project_usage(organization_id, project_id)
    );

ALTER TABLE metering.usage_hourly ENABLE ROW LEVEL SECURITY;
ALTER TABLE metering.usage_hourly FORCE ROW LEVEL SECURITY;
CREATE POLICY metering_hourly_owner_maintenance ON metering.usage_hourly
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
CREATE POLICY metering_hourly_tenant_select ON metering.usage_hourly
    FOR SELECT TO mycloud_app
    USING (
        organization_id = app_private.current_organization_id()
        AND app_private.can_read_project_usage(organization_id, project_id)
    );

ALTER TABLE metering.current_usage ENABLE ROW LEVEL SECURITY;
ALTER TABLE metering.current_usage FORCE ROW LEVEL SECURITY;
CREATE POLICY metering_current_owner_maintenance ON metering.current_usage
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
CREATE POLICY metering_current_tenant_select ON metering.current_usage
    FOR SELECT TO mycloud_app
    USING (
        organization_id = app_private.current_organization_id()
        AND app_private.can_read_project_usage(organization_id, project_id)
    );

-- Immutable event log. The non-login database owner may delete only through
-- reviewed tenant/project cascades; all runtime roles are denied mutation.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION metering.reject_usage_event_mutation()
RETURNS TRIGGER
LANGUAGE plpgsql
SET search_path = pg_catalog
AS $$
BEGIN
    IF TG_OP = 'DELETE' AND current_user = 'mycloud_owner' THEN
        RETURN OLD;
    END IF;
    RAISE EXCEPTION 'metering usage events are immutable'
        USING ERRCODE = '42501';
END;
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION metering.reject_usage_event_mutation() FROM PUBLIC;
CREATE TRIGGER trg_metering_usage_events_immutable
BEFORE UPDATE OR DELETE ON metering.usage_events
FOR EACH ROW EXECUTE FUNCTION metering.reject_usage_event_mutation();

-- Projection trigger is the only writer to usage_hourly/current_usage. It is
-- SECURITY DEFINER-owned by mycloud_owner and uses a fixed search_path.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION metering.apply_usage_event_projection()
RETURNS TRIGGER
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
DECLARE
    v_bucket_start TIMESTAMPTZ;
BEGIN
    IF NEW.period_end > statement_timestamp() + interval '5 minutes' THEN
        RAISE EXCEPTION 'usage event period_end is too far in the future'
            USING ERRCODE = '23514';
    END IF;

    IF NEW.measurement_type = 'counter' THEN
        v_bucket_start := date_trunc('hour', NEW.period_end AT TIME ZONE 'UTC') AT TIME ZONE 'UTC';

        INSERT INTO metering.usage_hourly (
            organization_id, project_id, metric_key, bucket_start,
            event_count, quantity_total, min_quantity, max_quantity,
            first_event_at, last_event_at, updated_at
        ) VALUES (
            NEW.organization_id, NEW.project_id, NEW.metric_key, v_bucket_start,
            1, NEW.quantity, NEW.quantity, NEW.quantity,
            NEW.period_end, NEW.period_end, statement_timestamp()
        )
        ON CONFLICT (organization_id, project_id, metric_key, bucket_start)
        DO UPDATE SET
            event_count = metering.usage_hourly.event_count + 1,
            quantity_total = metering.usage_hourly.quantity_total + EXCLUDED.quantity_total,
            min_quantity = LEAST(metering.usage_hourly.min_quantity, EXCLUDED.min_quantity),
            max_quantity = GREATEST(metering.usage_hourly.max_quantity, EXCLUDED.max_quantity),
            first_event_at = LEAST(metering.usage_hourly.first_event_at, EXCLUDED.first_event_at),
            last_event_at = GREATEST(metering.usage_hourly.last_event_at, EXCLUDED.last_event_at),
            updated_at = statement_timestamp();
    ELSE
        INSERT INTO metering.current_usage (
            organization_id, project_id, metric_key, source_id,
            event_id, quantity, observed_at, updated_at
        ) VALUES (
            NEW.organization_id, NEW.project_id, NEW.metric_key, NEW.source_id,
            NEW.id, NEW.quantity, NEW.period_end, statement_timestamp()
        )
        ON CONFLICT (organization_id, project_id, metric_key, source_id)
        DO UPDATE SET
            event_id = EXCLUDED.event_id,
            quantity = EXCLUDED.quantity,
            observed_at = EXCLUDED.observed_at,
            updated_at = statement_timestamp()
        WHERE EXCLUDED.observed_at > metering.current_usage.observed_at
           OR (EXCLUDED.observed_at = metering.current_usage.observed_at
               AND EXCLUDED.event_id > metering.current_usage.event_id);
    END IF;

    RETURN NEW;
END;
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION metering.apply_usage_event_projection() FROM PUBLIC;
CREATE TRIGGER trg_metering_usage_events_project
AFTER INSERT ON metering.usage_events
FOR EACH ROW EXECUTE FUNCTION metering.apply_usage_event_projection();

-- Runtime API can append immutable events and read the catalogue/projections;
-- it cannot modify or delete events, and cannot write aggregate/current state.
REVOKE ALL ON TABLE metering.metric_catalog FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker;
REVOKE ALL ON TABLE metering.usage_events FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker;
REVOKE ALL ON TABLE metering.usage_hourly FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker;
REVOKE ALL ON TABLE metering.current_usage FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker;
GRANT SELECT ON metering.metric_catalog TO mycloud_app;
GRANT SELECT ON metering.usage_events TO mycloud_app;
GRANT INSERT (
    organization_id, project_id, metric_key, measurement_type,
    source_id, source_event_id, quantity, period_start, period_end, metadata
) ON metering.usage_events TO mycloud_app;
GRANT SELECT ON metering.usage_hourly, metering.current_usage TO mycloud_app;
REVOKE UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER ON metering.usage_events FROM mycloud_app;
REVOKE INSERT, UPDATE, DELETE, TRUNCATE, REFERENCES, TRIGGER
    ON metering.usage_hourly, metering.current_usage FROM mycloud_app;

-- Permission is restricted to project administrators. Read access continues
-- to use the existing usage.read permission seeded in migration 00011.
INSERT INTO iam.permissions (scope_type, permission_key, description)
VALUES ('project', 'usage.ingest', 'Append measured resource usage for a project')
ON CONFLICT (scope_type, permission_key) DO NOTHING;

INSERT INTO iam.role_permissions (scope_type, role_id, permission_key)
SELECT 'project', r.id, 'usage.ingest'
FROM iam.roles r
WHERE r.scope_type = 'project'
  AND r.role_key = 'admin'
ON CONFLICT DO NOTHING;

COMMENT ON TABLE metering.usage_events IS
    'Append-only measured resource usage events; quantities are exact decimal values and ingestion is idempotent per organization/source/event id.';
COMMENT ON TABLE metering.usage_hourly IS
    'Trigger-maintained hourly sums for counter metrics. Runtime API access is read-only.';
COMMENT ON TABLE metering.current_usage IS
    'Trigger-maintained latest gauge per project, metric and stable source. Runtime API access is read-only.';

-- +goose Down

DELETE FROM iam.role_permissions
WHERE scope_type = 'project' AND permission_key = 'usage.ingest';
DELETE FROM iam.permissions
WHERE scope_type = 'project' AND permission_key = 'usage.ingest';

DROP TRIGGER IF EXISTS trg_metering_usage_events_project ON metering.usage_events;
DROP TRIGGER IF EXISTS trg_metering_usage_events_immutable ON metering.usage_events;
DROP FUNCTION IF EXISTS metering.apply_usage_event_projection();
DROP FUNCTION IF EXISTS metering.reject_usage_event_mutation();
DROP TABLE IF EXISTS metering.current_usage;
DROP TABLE IF EXISTS metering.usage_hourly;
DROP TABLE IF EXISTS metering.usage_events;
DROP FUNCTION IF EXISTS app_private.can_ingest_project_usage(UUID, UUID);
DROP FUNCTION IF EXISTS metering.metadata_property_count(JSONB);
DROP TABLE IF EXISTS metering.metric_catalog;
DROP SCHEMA IF EXISTS metering;
