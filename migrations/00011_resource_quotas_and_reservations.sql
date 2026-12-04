-- +goose Up

-- Phase 1.5: resource quota, usage and reservation foundation.
-- This migration must execute with current_user = mycloud_owner.
-- +goose StatementBegin
DO $$
BEGIN
    IF current_user <> 'mycloud_owner' THEN
        RAISE EXCEPTION
            'Migration 00011 must run as mycloud_owner (current_user=%)',
            current_user;
    END IF;
END;
$$;
-- +goose StatementEnd

CREATE SCHEMA IF NOT EXISTS quotas;
REVOKE ALL ON SCHEMA quotas FROM PUBLIC;
GRANT USAGE ON SCHEMA quotas TO mycloud_app;

CREATE TABLE quotas.resource_catalog (
    resource_key TEXT PRIMARY KEY,
    unit TEXT NOT NULL,
    description TEXT NOT NULL,
    required_project_permission TEXT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    CONSTRAINT ck_quota_resource_key
        CHECK (resource_key ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$'),
    CONSTRAINT ck_quota_resource_unit
        CHECK (length(unit) BETWEEN 1 AND 24)
);

INSERT INTO quotas.resource_catalog
    (resource_key, unit, description, required_project_permission)
VALUES
    ('compute.instances', 'instance', 'Virtual machine instances', 'compute.instances.create'),
    ('compute.vcpu', 'vCPU', 'Virtual CPU cores', 'compute.instances.create'),
    ('compute.memory_mib', 'MiB', 'Virtual machine memory', 'compute.instances.create'),
    ('storage.volume_gib', 'GiB', 'Provisioned block volume capacity', 'storage.volumes.create'),
    ('network.public_ips', 'IP', 'Allocated public IPv4 addresses', 'network.networks.create')
ON CONFLICT (resource_key) DO UPDATE
SET unit = EXCLUDED.unit,
    description = EXCLUDED.description,
    required_project_permission = EXCLUDED.required_project_permission;

CREATE TABLE quotas.limits (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID NOT NULL
        REFERENCES tenancy.organizations(id) ON DELETE CASCADE,
    scope_type TEXT NOT NULL
        CHECK (scope_type IN ('organization', 'project')),
    scope_id UUID NOT NULL,
    project_id UUID,
    resource_key TEXT NOT NULL
        REFERENCES quotas.resource_catalog(resource_key) ON DELETE RESTRICT,
    hard_limit BIGINT NOT NULL CHECK (hard_limit >= 0),
    created_by_user_id UUID NOT NULL
        REFERENCES identity.users(id) ON DELETE RESTRICT,
    updated_by_user_id UUID NOT NULL
        REFERENCES identity.users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    CONSTRAINT ck_quota_limit_scope CHECK (
        (scope_type = 'organization' AND scope_id = organization_id AND project_id IS NULL)
        OR
        (scope_type = 'project' AND project_id IS NOT NULL AND scope_id = project_id)
    ),
    CONSTRAINT fk_quota_limit_project
        FOREIGN KEY (organization_id, project_id)
        REFERENCES tenancy.projects(organization_id, id) ON DELETE CASCADE,
    CONSTRAINT uq_quota_limit_scope_resource UNIQUE (scope_type, scope_id, resource_key)
);

CREATE INDEX idx_quota_limits_organization
    ON quotas.limits (organization_id, resource_key);
CREATE INDEX idx_quota_limits_project
    ON quotas.limits (organization_id, project_id, resource_key)
    WHERE scope_type = 'project';

CREATE TABLE quotas.usage (
    scope_type TEXT NOT NULL
        CHECK (scope_type IN ('organization', 'project')),
    scope_id UUID NOT NULL,
    organization_id UUID NOT NULL
        REFERENCES tenancy.organizations(id) ON DELETE CASCADE,
    project_id UUID,
    resource_key TEXT NOT NULL
        REFERENCES quotas.resource_catalog(resource_key) ON DELETE RESTRICT,
    allocated BIGINT NOT NULL DEFAULT 0 CHECK (allocated >= 0),
    reserved BIGINT NOT NULL DEFAULT 0 CHECK (reserved >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    CONSTRAINT ck_quota_usage_scope CHECK (
        (scope_type = 'organization' AND scope_id = organization_id AND project_id IS NULL)
        OR
        (scope_type = 'project' AND project_id IS NOT NULL AND scope_id = project_id)
    ),
    CONSTRAINT fk_quota_usage_project
        FOREIGN KEY (organization_id, project_id)
        REFERENCES tenancy.projects(organization_id, id) ON DELETE CASCADE,
    CONSTRAINT uq_quota_usage_scope_resource UNIQUE (scope_type, scope_id, resource_key)
);

CREATE INDEX idx_quota_usage_organization
    ON quotas.usage (organization_id, resource_key);
CREATE INDEX idx_quota_usage_project
    ON quotas.usage (organization_id, project_id, resource_key)
    WHERE scope_type = 'project';

CREATE TABLE quotas.reservation_groups (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID NOT NULL
        REFERENCES tenancy.organizations(id) ON DELETE CASCADE,
    project_id UUID NOT NULL,
    created_by_user_id UUID NOT NULL
        REFERENCES identity.users(id) ON DELETE RESTRICT,
    idempotency_key VARCHAR(128) NOT NULL,
    request_payload JSONB NOT NULL,
    status TEXT NOT NULL DEFAULT 'reserved'
        CHECK (status IN ('reserved', 'committed', 'released', 'expired')),
    expires_at TIMESTAMPTZ NOT NULL,
    external_resource_id TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    CONSTRAINT ck_reservation_idempotency_key
        CHECK (idempotency_key ~ '^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$'),
    CONSTRAINT fk_reservation_project
        FOREIGN KEY (organization_id, project_id)
        REFERENCES tenancy.projects(organization_id, id) ON DELETE CASCADE,
    CONSTRAINT uq_reservation_organization_idempotency
        UNIQUE (organization_id, idempotency_key),
    CONSTRAINT uq_reservation_group_tenant
        UNIQUE (id, organization_id, project_id)
);

CREATE INDEX idx_reservation_expiry
    ON quotas.reservation_groups (organization_id, expires_at)
    WHERE status = 'reserved';
CREATE INDEX idx_reservation_project_created
    ON quotas.reservation_groups (organization_id, project_id, created_at DESC);

CREATE TABLE quotas.reservation_items (
    reservation_id UUID NOT NULL,
    organization_id UUID NOT NULL,
    project_id UUID NOT NULL,
    resource_key TEXT NOT NULL
        REFERENCES quotas.resource_catalog(resource_key) ON DELETE RESTRICT,
    quantity BIGINT NOT NULL CHECK (quantity > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    PRIMARY KEY (reservation_id, resource_key),
    FOREIGN KEY (reservation_id, organization_id, project_id)
        REFERENCES quotas.reservation_groups(id, organization_id, project_id)
        ON DELETE CASCADE
);

CREATE INDEX idx_reservation_items_tenant_resource
    ON quotas.reservation_items (organization_id, project_id, resource_key);

-- Authorization wrappers are owned by mycloud_owner and call the restricted
-- mycloud_rls helper predicates through the owner-only EXECUTE grants.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_read_organization_quotas(
    target_organization_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT target_organization_id = app_private.current_organization_id()
       AND app_private.has_organization_permission(target_organization_id, 'quotas.read');
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_manage_organization_quotas(
    target_organization_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT target_organization_id = app_private.current_organization_id()
       AND app_private.has_organization_permission(target_organization_id, 'quotas.manage');
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_read_project_quotas(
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
       AND app_private.has_project_permission(target_organization_id, target_project_id, 'quotas.read');
$$;
-- +goose StatementEnd

-- Keep quota visibility separate from usage visibility. Organization quota
-- managers can inspect usage because lowering a limit requires that check.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_read_organization_usage(
    target_organization_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT target_organization_id = app_private.current_organization_id()
       AND (
           app_private.has_organization_permission(target_organization_id, 'usage.read')
           OR app_private.has_organization_permission(target_organization_id, 'billing.usage.read')
           OR app_private.has_organization_permission(target_organization_id, 'quotas.manage')
       );
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_read_project_usage(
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
       AND (
           app_private.has_project_permission(target_organization_id, target_project_id, 'usage.read')
           OR app_private.has_organization_permission(target_organization_id, 'quotas.manage')
       );
$$;
-- +goose StatementEnd

-- Project quota readers may see the inherited organization cap. This helper
-- avoids depending on tenancy.projects SELECT visibility, which is a separate
-- permission and must not be required merely to view a quota's effective cap.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_read_any_project_quotas(
    target_organization_id UUID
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
           FROM tenancy.project_memberships pm
           WHERE pm.organization_id = target_organization_id
             AND pm.user_id = app_private.current_user_id()
             AND pm.status = 'active'
             AND app_private.has_project_permission(
                 target_organization_id, pm.project_id, 'quotas.read'
             )
       );
$$;
-- +goose StatementEnd

-- Reservation creators can read their own reservation only while they
-- remain active members of both the organization and project. This prevents
-- stale row ownership from bypassing a later membership suspension/removal.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_read_own_reservation(
    target_organization_id UUID,
    target_project_id UUID,
    target_creator_user_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT target_organization_id = app_private.current_organization_id()
       AND target_creator_user_id = app_private.current_user_id()
       AND EXISTS (
           SELECT 1
           FROM tenancy.organizations o
           JOIN tenancy.organization_memberships om
             ON om.organization_id = o.id
            AND om.user_id = target_creator_user_id
            AND om.status = 'active'
           JOIN identity.users u
             ON u.id = om.user_id
            AND u.status = 'active'
           JOIN tenancy.projects p
             ON p.organization_id = o.id
            AND p.id = target_project_id
            AND p.status = 'active'
           JOIN tenancy.project_memberships pm
             ON pm.organization_id = p.organization_id
            AND pm.project_id = p.id
            AND pm.user_id = target_creator_user_id
            AND pm.status = 'active'
           WHERE o.id = target_organization_id
             AND o.status = 'active'
       );
$$;
-- +goose StatementEnd

-- An organization quota manager may set a project override without also
-- having project.read. Resolve project existence under the definer role, while
-- requiring the current tenant and organization-scoped quotas.manage.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.is_active_quota_project(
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
       AND app_private.can_manage_organization_quotas(target_organization_id)
       AND EXISTS (
           SELECT 1
           FROM tenancy.projects p
           WHERE p.organization_id = target_organization_id
             AND p.id = target_project_id
             AND p.status = 'active'
       );
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION app_private.can_read_any_project_quotas(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.is_active_quota_project(UUID, UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_read_own_reservation(UUID, UUID, UUID) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_private.can_read_any_project_quotas(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.is_active_quota_project(UUID, UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_read_own_reservation(UUID, UUID, UUID) TO mycloud_app;

REVOKE ALL ON FUNCTION app_private.can_read_organization_quotas(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_manage_organization_quotas(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_read_project_quotas(UUID, UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_read_organization_usage(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_read_project_usage(UUID, UUID) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_private.can_read_organization_quotas(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_manage_organization_quotas(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_read_project_quotas(UUID, UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_read_organization_usage(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_read_project_usage(UUID, UUID) TO mycloud_app;

-- All quota tables are forced through RLS. The owner maintenance policy is
-- reserved for reviewed SECURITY DEFINER functions and migration operations.
ALTER TABLE quotas.limits ENABLE ROW LEVEL SECURITY;
ALTER TABLE quotas.limits FORCE ROW LEVEL SECURITY;
CREATE POLICY quota_limits_owner_maintenance ON quotas.limits
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
CREATE POLICY quota_limits_tenant_select ON quotas.limits
    FOR SELECT TO mycloud_app
    USING (
        (scope_type = 'organization'
            AND (
                app_private.can_read_organization_quotas(organization_id)
                OR app_private.can_manage_organization_quotas(organization_id)
                OR app_private.can_read_any_project_quotas(organization_id)
            ))
        OR
        (scope_type = 'project'
            AND project_id IS NOT NULL
            AND (
                app_private.can_read_project_quotas(organization_id, project_id)
                OR app_private.can_manage_organization_quotas(organization_id)
            ))
    );
CREATE POLICY quota_limits_tenant_insert ON quotas.limits
    FOR INSERT TO mycloud_app
    WITH CHECK (
        app_private.can_manage_organization_quotas(organization_id)
        AND created_by_user_id = app_private.current_user_id()
        AND updated_by_user_id = app_private.current_user_id()
    );
CREATE POLICY quota_limits_tenant_update ON quotas.limits
    FOR UPDATE TO mycloud_app
    USING (app_private.can_manage_organization_quotas(organization_id))
    WITH CHECK (
        app_private.can_manage_organization_quotas(organization_id)
        AND updated_by_user_id = app_private.current_user_id()
    );
CREATE POLICY quota_limits_tenant_delete ON quotas.limits
    FOR DELETE TO mycloud_app
    USING (app_private.can_manage_organization_quotas(organization_id));

ALTER TABLE quotas.usage ENABLE ROW LEVEL SECURITY;
ALTER TABLE quotas.usage FORCE ROW LEVEL SECURITY;
CREATE POLICY quota_usage_owner_maintenance ON quotas.usage
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
CREATE POLICY quota_usage_tenant_select ON quotas.usage
    FOR SELECT TO mycloud_app
    USING (
        (scope_type = 'organization'
            AND app_private.can_read_organization_usage(organization_id))
        OR
        (scope_type = 'project'
            AND project_id IS NOT NULL
            AND app_private.can_read_project_usage(organization_id, project_id))
    );

ALTER TABLE quotas.reservation_groups ENABLE ROW LEVEL SECURITY;
ALTER TABLE quotas.reservation_groups FORCE ROW LEVEL SECURITY;
CREATE POLICY reservation_groups_owner_maintenance ON quotas.reservation_groups
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
CREATE POLICY reservation_groups_tenant_select ON quotas.reservation_groups
    FOR SELECT TO mycloud_app
    USING (
        app_private.can_read_own_reservation(
            organization_id, project_id, created_by_user_id
        )
        OR app_private.can_read_project_usage(organization_id, project_id)
        OR app_private.can_manage_organization_quotas(organization_id)
    );

ALTER TABLE quotas.reservation_items ENABLE ROW LEVEL SECURITY;
ALTER TABLE quotas.reservation_items FORCE ROW LEVEL SECURITY;
CREATE POLICY reservation_items_owner_maintenance ON quotas.reservation_items
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
CREATE POLICY reservation_items_tenant_select ON quotas.reservation_items
    FOR SELECT TO mycloud_app
    USING (
        EXISTS (
            SELECT 1
            FROM quotas.reservation_groups rg
            WHERE rg.id = reservation_id
              AND rg.organization_id = organization_id
              AND rg.project_id = project_id
              AND (
                  app_private.can_read_own_reservation(
                      organization_id, project_id, rg.created_by_user_id
                  )
                  OR app_private.can_read_project_usage(organization_id, project_id)
                  OR app_private.can_manage_organization_quotas(organization_id)
              )
        )
    );

-- Expiry is also swept lazily when a new reservation arrives. This keeps
-- abandoned reservations from consuming quota forever when a scheduler is
-- not yet deployed. The function is intentionally private to mycloud_owner;
-- callers cannot use it to mutate another tenant's ledger directly.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION quotas.expire_due_reservations(
    p_organization_id UUID,
    p_batch_size INTEGER DEFAULT 1000
)
RETURNS INTEGER
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
DECLARE
    v_group RECORD;
    v_item RECORD;
    v_count INTEGER := 0;
BEGIN
    IF p_organization_id IS NULL OR p_batch_size IS NULL
       OR p_batch_size < 1 OR p_batch_size > 1000 THEN
        RAISE EXCEPTION 'invalid reservation expiry scope or batch size'
            USING ERRCODE = '22023';
    END IF;

    FOR v_group IN
        SELECT id, project_id
        FROM quotas.reservation_groups
        WHERE organization_id = p_organization_id
          AND status = 'reserved'
          AND expires_at <= statement_timestamp()
        ORDER BY expires_at, id
        LIMIT p_batch_size
        FOR UPDATE SKIP LOCKED
    LOOP
        FOR v_item IN
            SELECT resource_key, quantity
            FROM quotas.reservation_items
            WHERE reservation_id = v_group.id
            ORDER BY resource_key
        LOOP
            UPDATE quotas.usage
               SET reserved = reserved - v_item.quantity,
                   updated_at = statement_timestamp()
             WHERE resource_key = v_item.resource_key
               AND ((scope_type = 'organization' AND scope_id = p_organization_id)
                 OR (scope_type = 'project' AND scope_id = v_group.project_id));
        END LOOP;
        UPDATE quotas.reservation_groups
           SET status = 'expired', updated_at = statement_timestamp()
         WHERE id = v_group.id;
        v_count := v_count + 1;
    END LOOP;
    RETURN v_count;
END;
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION quotas.expire_due_reservations(UUID, INTEGER) FROM PUBLIC;

-- Resource reservations are created and transitioned only through these
-- SECURITY DEFINER functions. The API gets no direct INSERT/UPDATE/DELETE on
-- usage or reservation tables.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION quotas.reserve_resources(
    p_organization_id UUID,
    p_project_id UUID,
    p_actor_user_id UUID,
    p_idempotency_key TEXT,
    p_items JSONB,
    p_ttl_seconds INTEGER DEFAULT 300
)
RETURNS UUID
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
DECLARE
    v_existing_id UUID;
    v_existing_project_id UUID;
    v_existing_actor_id UUID;
    v_existing_payload JSONB;
    v_existing_status TEXT;
    v_existing_expires_at TIMESTAMPTZ;
    v_reservation_id UUID;
    v_item RECORD;
    v_required_permission TEXT;
    v_organization_limit BIGINT;
    v_project_limit BIGINT;
    v_effective_limit BIGINT;
    v_org_allocated BIGINT;
    v_org_reserved BIGINT;
    v_project_allocated BIGINT;
    v_project_reserved BIGINT;
BEGIN
    IF p_actor_user_id IS DISTINCT FROM app_private.current_user_id()
       OR p_organization_id IS DISTINCT FROM app_private.current_organization_id() THEN
        RAISE EXCEPTION 'reservation tenant context mismatch'
            USING ERRCODE = '42501';
    END IF;
    IF p_project_id IS NULL
       OR p_idempotency_key IS NULL
       OR p_idempotency_key !~ '^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$'
       OR p_ttl_seconds IS NULL
       OR p_ttl_seconds < 1
       OR p_ttl_seconds > 86400
       OR p_items IS NULL
       OR jsonb_typeof(p_items) <> 'array' THEN
        RAISE EXCEPTION 'invalid reservation request'
            USING ERRCODE = '22023';
    END IF;
    IF jsonb_array_length(p_items) < 1 OR jsonb_array_length(p_items) > 20 THEN
        RAISE EXCEPTION 'invalid reservation item count'
            USING ERRCODE = '22023';
    END IF;
    IF EXISTS (
        SELECT 1
        FROM jsonb_to_recordset(p_items) AS x(resource_key TEXT, quantity BIGINT)
        GROUP BY resource_key
        HAVING count(*) > 1
    ) OR EXISTS (
        SELECT 1
        FROM jsonb_to_recordset(p_items) AS x(resource_key TEXT, quantity BIGINT)
        WHERE resource_key IS NULL OR quantity IS NULL OR quantity <= 0
    ) THEN
        RAISE EXCEPTION 'invalid or duplicate reservation item'
            USING ERRCODE = '22023';
    END IF;
    IF NOT EXISTS (
        SELECT 1
        FROM tenancy.projects p
        JOIN identity.users u
          ON u.id = p_actor_user_id
         AND u.status = 'active'
        JOIN tenancy.project_memberships pm
          ON pm.organization_id = p.organization_id
         AND pm.project_id = p.id
         AND pm.user_id = p_actor_user_id
         AND pm.status = 'active'
        JOIN tenancy.organization_memberships om
          ON om.organization_id = p.organization_id
         AND om.user_id = p_actor_user_id
         AND om.status = 'active'
        JOIN tenancy.organizations o
          ON o.id = p.organization_id AND o.status = 'active'
        WHERE p.id = p_project_id
          AND p.organization_id = p_organization_id
          AND p.status = 'active'
    ) THEN
        RAISE EXCEPTION 'project is not available to the reservation actor'
            USING ERRCODE = '42501';
    END IF;

    -- Authorization must be re-evaluated before the idempotency replay path.
    -- Otherwise a user whose resource permission was revoked could replay an
    -- old key and retrieve an active reservation identifier.
    FOR v_item IN
        SELECT x.resource_key
        FROM jsonb_to_recordset(p_items) AS x(resource_key TEXT, quantity BIGINT)
        ORDER BY x.resource_key
    LOOP
        SELECT required_project_permission
          INTO v_required_permission
          FROM quotas.resource_catalog
         WHERE resource_key = v_item.resource_key
           AND enabled = TRUE;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'unknown or disabled quota resource: %', v_item.resource_key
                USING ERRCODE = '22023';
        END IF;
        IF NOT app_private.has_project_permission(
            p_organization_id, p_project_id, v_required_permission
        ) THEN
            RAISE EXCEPTION 'resource reservation permission denied for %', v_item.resource_key
                USING ERRCODE = '42501';
        END IF;
    END LOOP;

    PERFORM pg_advisory_xact_lock(
        hashtextextended(p_organization_id::TEXT || ':' || p_idempotency_key, 0)
    );

    SELECT id, project_id, created_by_user_id, request_payload, status, expires_at
      INTO v_existing_id, v_existing_project_id, v_existing_actor_id,
           v_existing_payload, v_existing_status, v_existing_expires_at
      FROM quotas.reservation_groups
     WHERE organization_id = p_organization_id
       AND idempotency_key = p_idempotency_key;
    IF FOUND THEN
        IF v_existing_actor_id IS DISTINCT FROM p_actor_user_id
           OR v_existing_project_id IS DISTINCT FROM p_project_id
           OR v_existing_payload IS DISTINCT FROM p_items THEN
            RAISE EXCEPTION 'idempotency key was already used with a different request'
                USING ERRCODE = '23505';
        END IF;
        -- Idempotent replay is also a reservation attempt. Do not return a
        -- stale 'reserved' row while leaving its expired counters allocated.
        IF v_existing_status = 'reserved'
           AND v_existing_expires_at <= statement_timestamp() THEN
            PERFORM quotas.expire_due_reservations(p_organization_id, 1000);
        END IF;
        RETURN v_existing_id;
    END IF;

    -- Lock all organization/project limits in deterministic resource order
    -- before the expiry sweep. SetLimit follows this same limit-before-usage
    -- order, avoiding a cycle between expiry and concurrent limit changes.
    FOR v_item IN
        SELECT x.resource_key
        FROM jsonb_to_recordset(p_items) AS x(resource_key TEXT, quantity BIGINT)
        ORDER BY x.resource_key
    LOOP
        SELECT required_project_permission
          INTO v_required_permission
          FROM quotas.resource_catalog
         WHERE resource_key = v_item.resource_key
           AND enabled = TRUE;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'unknown or disabled quota resource: %', v_item.resource_key
                USING ERRCODE = '22023';
        END IF;
        IF NOT app_private.has_project_permission(
            p_organization_id, p_project_id, v_required_permission
        ) THEN
            RAISE EXCEPTION 'resource reservation permission denied for %', v_item.resource_key
                USING ERRCODE = '42501';
        END IF;

        SELECT hard_limit
          INTO v_organization_limit
          FROM quotas.limits
         WHERE scope_type = 'organization'
           AND scope_id = p_organization_id
           AND resource_key = v_item.resource_key
         FOR UPDATE;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'quota_not_configured: %', v_item.resource_key
                USING ERRCODE = 'P0001';
        END IF;

        SELECT hard_limit
          INTO v_project_limit
          FROM quotas.limits
         WHERE scope_type = 'project'
           AND scope_id = p_project_id
           AND resource_key = v_item.resource_key
         FOR UPDATE;
    END LOOP;

    -- The sweep runs after limit locks and before usage rows are locked. The
    -- entire sweep and the new reservation share this transaction.
    PERFORM quotas.expire_due_reservations(p_organization_id, 1000);

    -- All resources are checked and usage rows locked in key order. Each
    -- reservation updates organization and project counters in one tx.
    FOR v_item IN
        SELECT x.resource_key, x.quantity
        FROM jsonb_to_recordset(p_items) AS x(resource_key TEXT, quantity BIGINT)
        ORDER BY x.resource_key
    LOOP
        SELECT required_project_permission
          INTO v_required_permission
          FROM quotas.resource_catalog
         WHERE resource_key = v_item.resource_key
           AND enabled = TRUE;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'unknown or disabled quota resource: %', v_item.resource_key
                USING ERRCODE = '22023';
        END IF;
        IF NOT app_private.has_project_permission(
            p_organization_id, p_project_id, v_required_permission
        ) THEN
            RAISE EXCEPTION 'resource reservation permission denied for %', v_item.resource_key
                USING ERRCODE = '42501';
        END IF;

        SELECT hard_limit
          INTO v_organization_limit
          FROM quotas.limits
         WHERE scope_type = 'organization'
           AND scope_id = p_organization_id
           AND resource_key = v_item.resource_key
         FOR UPDATE;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'quota_not_configured: %', v_item.resource_key
                USING ERRCODE = 'P0001';
        END IF;

        SELECT hard_limit
          INTO v_project_limit
          FROM quotas.limits
         WHERE scope_type = 'project'
           AND scope_id = p_project_id
           AND resource_key = v_item.resource_key
         FOR UPDATE;
        IF NOT FOUND THEN
            v_project_limit := v_organization_limit;
        END IF;

        INSERT INTO quotas.usage
            (scope_type, scope_id, organization_id, project_id, resource_key)
        VALUES
            ('organization', p_organization_id, p_organization_id, NULL, v_item.resource_key),
            ('project', p_project_id, p_organization_id, p_project_id, v_item.resource_key)
        ON CONFLICT (scope_type, scope_id, resource_key) DO NOTHING;

        SELECT allocated, reserved
          INTO v_org_allocated, v_org_reserved
          FROM quotas.usage
         WHERE scope_type = 'organization'
           AND scope_id = p_organization_id
           AND resource_key = v_item.resource_key
         FOR UPDATE;
        SELECT allocated, reserved
          INTO v_project_allocated, v_project_reserved
          FROM quotas.usage
         WHERE scope_type = 'project'
           AND scope_id = p_project_id
           AND resource_key = v_item.resource_key
         FOR UPDATE;

        -- Subtraction-based checks avoid BIGINT addition overflow while
        -- preserving a clear quota_exceeded result for oversized inputs.
        IF v_org_allocated > v_organization_limit
           OR v_org_reserved > v_organization_limit - v_org_allocated THEN
            RAISE EXCEPTION 'quota_exceeded: organization resource %', v_item.resource_key
                USING ERRCODE = 'P0001';
        END IF;
        IF v_item.quantity > v_organization_limit - v_org_allocated - v_org_reserved THEN
            RAISE EXCEPTION 'quota_exceeded: organization resource %', v_item.resource_key
                USING ERRCODE = 'P0001';
        END IF;

        v_effective_limit := LEAST(v_organization_limit, v_project_limit);
        IF v_project_allocated > v_effective_limit
           OR v_project_reserved > v_effective_limit - v_project_allocated THEN
            RAISE EXCEPTION 'quota_exceeded: project resource %', v_item.resource_key
                USING ERRCODE = 'P0001';
        END IF;
        IF v_item.quantity > v_effective_limit - v_project_allocated - v_project_reserved THEN
            RAISE EXCEPTION 'quota_exceeded: project resource %', v_item.resource_key
                USING ERRCODE = 'P0001';
        END IF;
    END LOOP;

    INSERT INTO quotas.reservation_groups (
        organization_id, project_id, created_by_user_id,
        idempotency_key, request_payload, expires_at
    )
    VALUES (
        p_organization_id, p_project_id, p_actor_user_id,
        p_idempotency_key, p_items,
        statement_timestamp() + make_interval(secs => p_ttl_seconds)
    )
    RETURNING id INTO v_reservation_id;

    FOR v_item IN
        SELECT x.resource_key, x.quantity
        FROM jsonb_to_recordset(p_items) AS x(resource_key TEXT, quantity BIGINT)
        ORDER BY x.resource_key
    LOOP
        UPDATE quotas.usage
           SET reserved = reserved + v_item.quantity,
               updated_at = statement_timestamp()
         WHERE resource_key = v_item.resource_key
           AND (
               (scope_type = 'organization' AND scope_id = p_organization_id)
               OR (scope_type = 'project' AND scope_id = p_project_id)
           );

        INSERT INTO quotas.reservation_items (
            reservation_id, organization_id, project_id, resource_key, quantity
        ) VALUES (
            v_reservation_id, p_organization_id, p_project_id,
            v_item.resource_key, v_item.quantity
        );
    END LOOP;

    RETURN v_reservation_id;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION quotas.commit_reservation(
    p_organization_id UUID,
    p_reservation_id UUID,
    p_actor_user_id UUID,
    p_external_resource_id TEXT DEFAULT NULL
)
RETURNS TEXT
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
DECLARE
    v_group quotas.reservation_groups%ROWTYPE;
    v_item RECORD;
BEGIN
    IF p_actor_user_id IS DISTINCT FROM app_private.current_user_id()
       OR p_organization_id IS DISTINCT FROM app_private.current_organization_id() THEN
        RAISE EXCEPTION 'reservation tenant context mismatch' USING ERRCODE = '42501';
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM identity.users u
        WHERE u.id = p_actor_user_id AND u.status = 'active'
    ) THEN
        RAISE EXCEPTION 'reservation actor identity is not active' USING ERRCODE = '42501';
    END IF;
    SELECT * INTO v_group
      FROM quotas.reservation_groups
     WHERE id = p_reservation_id AND organization_id = p_organization_id
     FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'reservation not found' USING ERRCODE = 'P0002';
    END IF;
    IF (v_group.created_by_user_id <> p_actor_user_id
        AND NOT app_private.can_manage_organization_quotas(p_organization_id))
       OR (
            NOT app_private.can_manage_organization_quotas(p_organization_id)
            AND NOT EXISTS (
                SELECT 1
                FROM tenancy.organization_memberships om
                JOIN tenancy.project_memberships pm
                  ON pm.organization_id = om.organization_id
                 AND pm.user_id = om.user_id
                WHERE om.organization_id = p_organization_id
                  AND om.user_id = p_actor_user_id
                  AND om.status = 'active'
                  AND pm.project_id = v_group.project_id
                  AND pm.status = 'active'
            )
       ) THEN
        RAISE EXCEPTION 'reservation transition permission denied' USING ERRCODE = '42501';
    END IF;
    IF v_group.status = 'committed' THEN
        RETURN v_group.status;
    END IF;
    IF v_group.status <> 'reserved' THEN
        RETURN v_group.status;
    END IF;

    -- A creator must still possess the resource-specific permission at
    -- commit time. Organization quota managers remain able to recover or
    -- finalize reservations administratively without project membership.
    IF NOT app_private.can_manage_organization_quotas(p_organization_id) THEN
        FOR v_item IN
            SELECT c.required_project_permission
            FROM quotas.reservation_items i
            JOIN quotas.resource_catalog c USING (resource_key)
            WHERE i.reservation_id = p_reservation_id
            ORDER BY i.resource_key
        LOOP
            IF NOT app_private.has_project_permission(
                p_organization_id, v_group.project_id, v_item.required_project_permission
            ) THEN
                RAISE EXCEPTION 'reservation commit permission was revoked'
                    USING ERRCODE = '42501';
            END IF;
        END LOOP;
    END IF;

    IF v_group.expires_at <= statement_timestamp() THEN
        FOR v_item IN
            SELECT resource_key, quantity
            FROM quotas.reservation_items
            WHERE reservation_id = p_reservation_id
            ORDER BY resource_key
        LOOP
            UPDATE quotas.usage
               SET reserved = reserved - v_item.quantity,
                   updated_at = statement_timestamp()
             WHERE resource_key = v_item.resource_key
               AND ((scope_type = 'organization' AND scope_id = p_organization_id)
                 OR (scope_type = 'project' AND scope_id = v_group.project_id));
        END LOOP;
        UPDATE quotas.reservation_groups
           SET status = 'expired', updated_at = statement_timestamp()
         WHERE id = p_reservation_id;
        RETURN 'expired';
    END IF;

    FOR v_item IN
        SELECT resource_key, quantity
        FROM quotas.reservation_items
        WHERE reservation_id = p_reservation_id
        ORDER BY resource_key
    LOOP
        UPDATE quotas.usage
           SET reserved = reserved - v_item.quantity,
               allocated = allocated + v_item.quantity,
               updated_at = statement_timestamp()
         WHERE resource_key = v_item.resource_key
           AND ((scope_type = 'organization' AND scope_id = p_organization_id)
             OR (scope_type = 'project' AND scope_id = v_group.project_id));
    END LOOP;

    UPDATE quotas.reservation_groups
       SET status = 'committed',
           external_resource_id = NULLIF(p_external_resource_id, ''),
           updated_at = statement_timestamp()
     WHERE id = p_reservation_id;
    RETURN 'committed';
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION quotas.release_reservation(
    p_organization_id UUID,
    p_reservation_id UUID,
    p_actor_user_id UUID
)
RETURNS TEXT
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
DECLARE
    v_group quotas.reservation_groups%ROWTYPE;
    v_item RECORD;
BEGIN
    IF p_actor_user_id IS DISTINCT FROM app_private.current_user_id()
       OR p_organization_id IS DISTINCT FROM app_private.current_organization_id() THEN
        RAISE EXCEPTION 'reservation tenant context mismatch' USING ERRCODE = '42501';
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM identity.users u
        WHERE u.id = p_actor_user_id AND u.status = 'active'
    ) THEN
        RAISE EXCEPTION 'reservation actor identity is not active' USING ERRCODE = '42501';
    END IF;
    SELECT * INTO v_group
      FROM quotas.reservation_groups
     WHERE id = p_reservation_id AND organization_id = p_organization_id
     FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'reservation not found' USING ERRCODE = 'P0002';
    END IF;
    IF (v_group.created_by_user_id <> p_actor_user_id
        AND NOT app_private.can_manage_organization_quotas(p_organization_id))
       OR (
            NOT app_private.can_manage_organization_quotas(p_organization_id)
            AND NOT EXISTS (
                SELECT 1
                FROM tenancy.organization_memberships om
                JOIN tenancy.project_memberships pm
                  ON pm.organization_id = om.organization_id
                 AND pm.user_id = om.user_id
                WHERE om.organization_id = p_organization_id
                  AND om.user_id = p_actor_user_id
                  AND om.status = 'active'
                  AND pm.project_id = v_group.project_id
                  AND pm.status = 'active'
            )
       ) THEN
        RAISE EXCEPTION 'reservation transition permission denied' USING ERRCODE = '42501';
    END IF;
    IF v_group.status IN ('released', 'expired') THEN
        RETURN v_group.status;
    END IF;

    FOR v_item IN
        SELECT resource_key, quantity
        FROM quotas.reservation_items
        WHERE reservation_id = p_reservation_id
        ORDER BY resource_key
    LOOP
        IF v_group.status = 'reserved' THEN
            UPDATE quotas.usage
               SET reserved = reserved - v_item.quantity,
                   updated_at = statement_timestamp()
             WHERE resource_key = v_item.resource_key
               AND ((scope_type = 'organization' AND scope_id = p_organization_id)
                 OR (scope_type = 'project' AND scope_id = v_group.project_id));
        ELSIF v_group.status = 'committed' THEN
            UPDATE quotas.usage
               SET allocated = allocated - v_item.quantity,
                   updated_at = statement_timestamp()
             WHERE resource_key = v_item.resource_key
               AND ((scope_type = 'organization' AND scope_id = p_organization_id)
                 OR (scope_type = 'project' AND scope_id = v_group.project_id));
        END IF;
    END LOOP;

    UPDATE quotas.reservation_groups
       SET status = 'released', updated_at = statement_timestamp()
     WHERE id = p_reservation_id;
    RETURN 'released';
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION quotas.expire_reservations(
    p_organization_id UUID,
    p_actor_user_id UUID,
    p_batch_size INTEGER DEFAULT 100
)
RETURNS INTEGER
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
BEGIN
    IF p_actor_user_id IS DISTINCT FROM app_private.current_user_id()
       OR p_organization_id IS DISTINCT FROM app_private.current_organization_id()
       OR p_batch_size IS NULL OR p_batch_size < 1 OR p_batch_size > 1000
       OR NOT app_private.can_manage_organization_quotas(p_organization_id) THEN
        RAISE EXCEPTION 'reservation expiry permission denied or invalid batch size'
            USING ERRCODE = '42501';
    END IF;

    RETURN quotas.expire_due_reservations(p_organization_id, p_batch_size);
END;
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION quotas.reserve_resources(UUID, UUID, UUID, TEXT, JSONB, INTEGER) FROM PUBLIC;
REVOKE ALL ON FUNCTION quotas.commit_reservation(UUID, UUID, UUID, TEXT) FROM PUBLIC;
REVOKE ALL ON FUNCTION quotas.release_reservation(UUID, UUID, UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION quotas.expire_reservations(UUID, UUID, INTEGER) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION quotas.reserve_resources(UUID, UUID, UUID, TEXT, JSONB, INTEGER) TO mycloud_app;
GRANT EXECUTE ON FUNCTION quotas.commit_reservation(UUID, UUID, UUID, TEXT) TO mycloud_app;
GRANT EXECUTE ON FUNCTION quotas.release_reservation(UUID, UUID, UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION quotas.expire_reservations(UUID, UUID, INTEGER) TO mycloud_app;

-- App privileges are deliberately read-only for counters and reservation
-- records. Mutations use the reviewed SECURITY DEFINER transitions above.
GRANT SELECT ON quotas.resource_catalog, quotas.limits TO mycloud_app;
REVOKE INSERT, UPDATE, DELETE ON quotas.limits FROM mycloud_app;
GRANT INSERT (
    organization_id, scope_type, scope_id, project_id, resource_key,
    hard_limit, created_by_user_id, updated_by_user_id
) ON quotas.limits TO mycloud_app;
GRANT UPDATE (hard_limit, updated_by_user_id, updated_at)
ON quotas.limits TO mycloud_app;
GRANT SELECT ON quotas.usage, quotas.reservation_groups, quotas.reservation_items TO mycloud_app;

-- Organization quota administration and read permissions.
INSERT INTO iam.permissions (scope_type, permission_key, description)
VALUES
    ('organization', 'quotas.read', 'Read organization and project quotas'),
    ('organization', 'quotas.manage', 'Create and update organization and project quota limits'),
    ('organization', 'usage.read', 'Read resource usage and reservation summaries')
ON CONFLICT (scope_type, permission_key) DO NOTHING;

INSERT INTO iam.role_permissions (scope_type, role_id, permission_key)
SELECT 'organization', r.id, p.permission_key
FROM iam.roles r
JOIN iam.permissions p ON p.scope_type = 'organization'
WHERE r.scope_type = 'organization'
  AND r.role_key IN ('owner', 'admin')
  AND p.permission_key IN ('quotas.read', 'quotas.manage', 'usage.read')
ON CONFLICT DO NOTHING;

INSERT INTO iam.role_permissions (scope_type, role_id, permission_key)
SELECT 'organization', r.id, p.permission_key
FROM iam.roles r
JOIN iam.permissions p ON p.scope_type = 'organization'
WHERE r.scope_type = 'organization'
  AND r.role_key = 'billing_admin'
  AND p.permission_key IN ('quotas.read', 'usage.read')
ON CONFLICT DO NOTHING;

INSERT INTO iam.permissions (scope_type, permission_key, description)
VALUES
    ('project', 'quotas.read', 'Read project quota limits'),
    ('project', 'usage.read', 'Read project resource usage')
ON CONFLICT (scope_type, permission_key) DO NOTHING;

INSERT INTO iam.role_permissions (scope_type, role_id, permission_key)
SELECT 'project', r.id, p.permission_key
FROM iam.roles r
JOIN iam.permissions p ON p.scope_type = 'project'
WHERE r.scope_type = 'project'
  AND r.role_key IN ('admin', 'developer', 'viewer')
  AND p.permission_key IN ('quotas.read', 'usage.read')
ON CONFLICT DO NOTHING;

-- +goose Down

DELETE FROM iam.role_permissions
WHERE (scope_type, permission_key) IN (
    ('organization', 'quotas.read'),
    ('organization', 'quotas.manage'),
    ('organization', 'usage.read'),
    ('project', 'quotas.read'),
    ('project', 'usage.read')
);
DELETE FROM iam.permissions
WHERE (scope_type, permission_key) IN (
    ('organization', 'quotas.read'),
    ('organization', 'quotas.manage'),
    ('organization', 'usage.read'),
    ('project', 'quotas.read'),
    ('project', 'usage.read')
);

-- Drop quota functions first because they reference the quota tables.
DROP FUNCTION IF EXISTS quotas.expire_reservations(UUID, UUID, INTEGER);
DROP FUNCTION IF EXISTS quotas.expire_due_reservations(UUID, INTEGER);
DROP FUNCTION IF EXISTS quotas.release_reservation(UUID, UUID, UUID);
DROP FUNCTION IF EXISTS quotas.commit_reservation(UUID, UUID, UUID, TEXT);
DROP FUNCTION IF EXISTS quotas.reserve_resources(UUID, UUID, UUID, TEXT, JSONB, INTEGER);

-- Policies on these tables depend on the app_private authorization wrappers.
-- Drop the tables before dropping those wrappers.
DROP TABLE IF EXISTS quotas.reservation_items;
DROP TABLE IF EXISTS quotas.reservation_groups;
DROP TABLE IF EXISTS quotas.usage;
DROP TABLE IF EXISTS quotas.limits;
DROP TABLE IF EXISTS quotas.resource_catalog;

DROP FUNCTION IF EXISTS app_private.is_active_quota_project(UUID, UUID);
DROP FUNCTION IF EXISTS app_private.can_read_own_reservation(UUID, UUID, UUID);
DROP FUNCTION IF EXISTS app_private.can_read_any_project_quotas(UUID);
DROP FUNCTION IF EXISTS app_private.can_read_project_usage(UUID, UUID);
DROP FUNCTION IF EXISTS app_private.can_read_organization_usage(UUID);
DROP FUNCTION IF EXISTS app_private.can_read_project_quotas(UUID, UUID);
DROP FUNCTION IF EXISTS app_private.can_manage_organization_quotas(UUID);
DROP FUNCTION IF EXISTS app_private.can_read_organization_quotas(UUID);
DROP SCHEMA IF EXISTS quotas;
