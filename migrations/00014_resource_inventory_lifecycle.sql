-- +goose Up

-- Phase 1.8: project-scoped resource inventory and lifecycle audit.
-- Migrations run as mycloud_owner; runtime writes are restricted to create
-- and the SECURITY DEFINER lifecycle transition function.
-- +goose StatementBegin
DO $$
BEGIN
    IF current_user <> 'mycloud_owner' THEN
        RAISE EXCEPTION 'Migration 00014 must run as mycloud_owner (current_user=%)', current_user;
    END IF;
END;
$$;
-- +goose StatementEnd

CREATE SCHEMA IF NOT EXISTS inventory;
REVOKE ALL ON SCHEMA inventory FROM PUBLIC;
GRANT USAGE ON SCHEMA inventory TO mycloud_app;

-- The two policy helpers are intentionally owned by mycloud_owner and use a
-- fixed search_path. They delegate permission evaluation to the established IAM
-- helper without granting the API direct access to the lower-level predicate.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_create_inventory_resource(
    target_organization_id UUID, target_project_id UUID
)
RETURNS BOOLEAN LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog AS $$
    SELECT target_organization_id = app_private.current_organization_id()
       AND EXISTS (SELECT 1 FROM tenancy.projects p
                   WHERE p.organization_id=target_organization_id AND p.id=target_project_id AND p.status='active')
       AND app_private.has_project_permission(target_organization_id,target_project_id,'inventory.resources.create');
$$;
CREATE OR REPLACE FUNCTION app_private.can_read_inventory_resource(
    target_organization_id UUID, target_project_id UUID
)
RETURNS BOOLEAN LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog AS $$
    SELECT target_organization_id = app_private.current_organization_id()
       AND EXISTS (SELECT 1 FROM tenancy.projects p
                   WHERE p.organization_id=target_organization_id AND p.id=target_project_id AND p.status='active')
       AND (app_private.has_project_permission(target_organization_id,target_project_id,'inventory.resources.read')
         OR app_private.has_project_permission(target_organization_id,target_project_id,'inventory.resources.manage')
         OR app_private.has_project_permission(target_organization_id,target_project_id,'inventory.resources.create'));
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION app_private.can_create_inventory_resource(UUID,UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_read_inventory_resource(UUID,UUID) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_private.can_create_inventory_resource(UUID,UUID),
    app_private.can_read_inventory_resource(UUID,UUID) TO mycloud_app;

-- CHECK constraints cannot use subqueries directly; this immutable helper
-- enforces the metadata property cap for all writers, not only HTTP clients.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION inventory.metadata_property_count(input_metadata JSONB)
RETURNS INTEGER LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE SET search_path=pg_catalog AS $$
    SELECT CASE WHEN pg_catalog.jsonb_typeof(input_metadata)='object'
        THEN (SELECT count(*)::integer FROM pg_catalog.jsonb_object_keys(input_metadata))
        ELSE -1 END;
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION inventory.metadata_property_count(JSONB) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION inventory.metadata_property_count(JSONB) TO mycloud_app;

CREATE TABLE inventory.resource_type_catalog (
    resource_type TEXT PRIMARY KEY,
    quota_resource_key TEXT NOT NULL REFERENCES quotas.resource_catalog(resource_key) ON DELETE RESTRICT,
    description TEXT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    CONSTRAINT uq_inventory_resource_type_quota UNIQUE(resource_type,quota_resource_key),
    CONSTRAINT ck_inventory_resource_type_catalog_key CHECK (resource_type ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$' AND length(resource_type)<=96)
);
INSERT INTO inventory.resource_type_catalog(resource_type,quota_resource_key,description) VALUES
 ('compute.instance','compute.instances','Virtual machine instance record'),
 ('compute.vcpu','compute.vcpu','Virtual CPU capacity record'),
 ('compute.memory','compute.memory_mib','Virtual machine memory capacity record'),
 ('storage.volume','storage.volume_gib','Block storage volume record'),
 ('network.public_ip','network.public_ips','Public IP allocation record')
ON CONFLICT(resource_type) DO UPDATE SET quota_resource_key=EXCLUDED.quota_resource_key,description=EXCLUDED.description;

CREATE TABLE inventory.resources (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID NOT NULL REFERENCES tenancy.organizations(id) ON DELETE CASCADE,
    project_id UUID NOT NULL,
    resource_type TEXT NOT NULL,
    resource_key TEXT NOT NULL,
    name TEXT NOT NULL,
    provider TEXT NOT NULL,
    region TEXT NOT NULL,
    quantity BIGINT NOT NULL CHECK (quantity > 0),
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending','provisioning','active','updating','deleting','deleted','failed')),
    external_resource_id TEXT,
    reservation_id UUID NOT NULL,
    idempotency_key VARCHAR(128) NOT NULL,
    failure_reason TEXT,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_by_user_id UUID NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    deleted_at TIMESTAMPTZ,
    CONSTRAINT fk_inventory_resource_project FOREIGN KEY (organization_id,project_id)
        REFERENCES tenancy.projects(organization_id,id) ON DELETE CASCADE,
    CONSTRAINT uq_inventory_resource_idempotency UNIQUE (organization_id,project_id,idempotency_key),
    CONSTRAINT uq_inventory_resource_reservation UNIQUE (reservation_id),
    CONSTRAINT uq_inventory_resource_tenant UNIQUE (id,organization_id,project_id),
    CONSTRAINT fk_inventory_resource_type FOREIGN KEY (resource_type,resource_key)
        REFERENCES inventory.resource_type_catalog(resource_type,quota_resource_key) ON DELETE RESTRICT,
    CONSTRAINT fk_inventory_resource_reservation FOREIGN KEY (reservation_id,organization_id,project_id)
        REFERENCES quotas.reservation_groups(id,organization_id,project_id) ON DELETE CASCADE,
    CONSTRAINT ck_inventory_resource_type CHECK (resource_type ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$' AND length(resource_type)<=96),
    CONSTRAINT ck_inventory_resource_name CHECK (length(name) BETWEEN 1 AND 128),
    CONSTRAINT ck_inventory_resource_key_length CHECK (length(resource_key)<=96),
    CONSTRAINT ck_inventory_resource_provider CHECK (provider ~ '^[A-Za-z0-9][A-Za-z0-9._:/-]{0,255}$'),
    CONSTRAINT ck_inventory_resource_region CHECK (region ~ '^[A-Za-z0-9][A-Za-z0-9._:/-]{0,255}$'),
    CONSTRAINT ck_inventory_resource_idempotency CHECK (idempotency_key ~ '^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$'),
    CONSTRAINT ck_inventory_resource_metadata CHECK (jsonb_typeof(metadata)='object' AND inventory.metadata_property_count(metadata)<=64 AND pg_column_size(metadata)<=16384),
    CONSTRAINT ck_inventory_resource_external_id CHECK (external_resource_id IS NULL OR length(external_resource_id)<=256),
    CONSTRAINT ck_inventory_resource_failure_reason CHECK (failure_reason IS NULL OR length(failure_reason)<=512),
    CONSTRAINT ck_inventory_resource_deleted_at CHECK ((status='deleted')=(deleted_at IS NOT NULL))
);
CREATE INDEX idx_inventory_resources_project_status ON inventory.resources(organization_id,project_id,status,created_at DESC);
CREATE INDEX idx_inventory_resources_external_id ON inventory.resources(provider,external_resource_id) WHERE external_resource_id IS NOT NULL;

CREATE TABLE inventory.lifecycle_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID NOT NULL,
    project_id UUID NOT NULL,
    resource_id UUID NOT NULL,
    from_status TEXT,
    to_status TEXT NOT NULL,
    actor_user_id UUID NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    reason TEXT,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    FOREIGN KEY (organization_id,project_id) REFERENCES tenancy.projects(organization_id,id) ON DELETE CASCADE,
    FOREIGN KEY (resource_id,organization_id,project_id)
        REFERENCES inventory.resources(id,organization_id,project_id) ON DELETE CASCADE
);
CREATE INDEX idx_inventory_lifecycle_resource_time ON inventory.lifecycle_events(organization_id,project_id,resource_id,occurred_at,id);

ALTER TABLE inventory.resources ENABLE ROW LEVEL SECURITY;
ALTER TABLE inventory.resources FORCE ROW LEVEL SECURITY;
CREATE POLICY inventory_resources_owner ON inventory.resources FOR ALL TO mycloud_owner USING(TRUE) WITH CHECK(TRUE);
CREATE POLICY inventory_resources_select ON inventory.resources FOR SELECT TO mycloud_app
    USING(app_private.can_read_inventory_resource(organization_id,project_id));
CREATE POLICY inventory_resources_insert ON inventory.resources FOR INSERT TO mycloud_app
    WITH CHECK(app_private.can_create_inventory_resource(organization_id,project_id)
      AND created_by_user_id=app_private.current_user_id() AND status='pending'
      AND EXISTS (SELECT 1 FROM inventory.resource_type_catalog rtc
                  WHERE rtc.resource_type=inventory.resources.resource_type AND rtc.quota_resource_key=inventory.resources.resource_key AND rtc.enabled=TRUE));

ALTER TABLE inventory.lifecycle_events ENABLE ROW LEVEL SECURITY;
ALTER TABLE inventory.lifecycle_events FORCE ROW LEVEL SECURITY;
CREATE POLICY inventory_lifecycle_owner ON inventory.lifecycle_events FOR ALL TO mycloud_owner USING(TRUE) WITH CHECK(TRUE);
CREATE POLICY inventory_lifecycle_select ON inventory.lifecycle_events FOR SELECT TO mycloud_app
    USING(app_private.can_read_inventory_resource(organization_id,project_id));

-- The trigger writes the append-only lifecycle journal on initial registration
-- and every actual state change. The API has no direct journal write privilege.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION inventory.record_lifecycle_event()
RETURNS TRIGGER LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE actor UUID;
BEGIN
    actor := CASE WHEN TG_OP='INSERT' THEN NEW.created_by_user_id ELSE app_private.current_user_id() END;
    IF TG_OP='INSERT' THEN
        INSERT INTO inventory.lifecycle_events(organization_id,project_id,resource_id,from_status,to_status,actor_user_id,reason)
        VALUES(NEW.organization_id,NEW.project_id,NEW.id,NULL,NEW.status,actor,'resource_registered');
        RETURN NEW;
    END IF;
    IF OLD.status IS DISTINCT FROM NEW.status THEN
        INSERT INTO inventory.lifecycle_events(organization_id,project_id,resource_id,from_status,to_status,actor_user_id,reason)
        VALUES(NEW.organization_id,NEW.project_id,NEW.id,OLD.status,NEW.status,actor,
          CASE WHEN NEW.status='failed' THEN NEW.failure_reason ELSE NULL END);
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION inventory.record_lifecycle_event() FROM PUBLIC;
CREATE TRIGGER trg_inventory_resource_lifecycle_insert AFTER INSERT ON inventory.resources
    FOR EACH ROW EXECUTE FUNCTION inventory.record_lifecycle_event();
CREATE TRIGGER trg_inventory_resource_lifecycle_update AFTER UPDATE OF status ON inventory.resources
    FOR EACH ROW EXECUTE FUNCTION inventory.record_lifecycle_event();

-- All transitions are serialized by SELECT FOR UPDATE. A repeated transition
-- to the current state is a safe no-op, allowing callers to retry quota saga
-- completion after transient failures.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION inventory.transition_resource(
    p_organization_id UUID,p_project_id UUID,p_resource_id UUID,p_actor_user_id UUID,
    p_to_status TEXT,p_external_resource_id TEXT DEFAULT NULL,p_failure_reason TEXT DEFAULT NULL
)
RETURNS TEXT LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE v_resource inventory.resources%ROWTYPE;
DECLARE v_allowed BOOLEAN := FALSE;
BEGIN
    IF p_actor_user_id IS DISTINCT FROM app_private.current_user_id()
       OR p_organization_id IS DISTINCT FROM app_private.current_organization_id()
       OR NOT app_private.has_project_permission(p_organization_id,p_project_id,'inventory.resources.manage') THEN
        RAISE EXCEPTION 'resource lifecycle permission denied' USING ERRCODE='42501';
    END IF;
    IF p_to_status IS NULL OR p_to_status NOT IN ('provisioning','active','updating','deleting','deleted','failed')
       OR length(COALESCE(p_external_resource_id,''))>256 OR length(COALESCE(p_failure_reason,''))>512 THEN
        RAISE EXCEPTION 'invalid resource lifecycle input' USING ERRCODE='22023';
    END IF;
    SELECT * INTO v_resource FROM inventory.resources
      WHERE organization_id=p_organization_id AND project_id=p_project_id AND id=p_resource_id FOR UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'resource not found' USING ERRCODE='P0002'; END IF;
    IF v_resource.status=p_to_status THEN RETURN v_resource.status; END IF;
    v_allowed := CASE v_resource.status
      WHEN 'pending' THEN p_to_status IN ('provisioning','failed','deleting')
      WHEN 'provisioning' THEN p_to_status IN ('active','failed','deleting')
      WHEN 'active' THEN p_to_status IN ('updating','deleting')
      WHEN 'updating' THEN p_to_status IN ('active','failed','deleting')
      WHEN 'failed' THEN p_to_status IN ('deleting')
      WHEN 'deleting' THEN p_to_status IN ('deleted','failed')
      ELSE FALSE END;
    IF NOT v_allowed THEN RAISE EXCEPTION 'invalid resource lifecycle transition' USING ERRCODE='P0001'; END IF;
    UPDATE inventory.resources SET status=p_to_status,
      external_resource_id=COALESCE(NULLIF(p_external_resource_id,''),external_resource_id),
      failure_reason=CASE WHEN p_to_status='failed' THEN NULLIF(p_failure_reason,'') ELSE NULL END,
      deleted_at=CASE WHEN p_to_status='deleted' THEN statement_timestamp() ELSE NULL END,
      updated_at=statement_timestamp()
      WHERE id=p_resource_id AND organization_id=p_organization_id AND project_id=p_project_id;
    RETURN p_to_status;
END;
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION inventory.transition_resource(UUID,UUID,UUID,UUID,TEXT,TEXT,TEXT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION inventory.transition_resource(UUID,UUID,UUID,UUID,TEXT,TEXT,TEXT) TO mycloud_app;

REVOKE ALL ON inventory.resource_type_catalog FROM PUBLIC,mycloud_app,mycloud_worker,mycloud_quota_worker;
GRANT SELECT ON inventory.resource_type_catalog TO mycloud_app;
REVOKE INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER ON inventory.resource_type_catalog FROM mycloud_app;
REVOKE ALL ON inventory.resources FROM PUBLIC,mycloud_app,mycloud_worker,mycloud_quota_worker;
REVOKE ALL ON inventory.lifecycle_events FROM PUBLIC,mycloud_app,mycloud_worker,mycloud_quota_worker;
GRANT SELECT ON inventory.resources,inventory.lifecycle_events TO mycloud_app;
GRANT INSERT(organization_id,project_id,resource_type,resource_key,name,provider,region,quantity,reservation_id,idempotency_key,metadata,created_by_user_id)
    ON inventory.resources TO mycloud_app;
REVOKE UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER ON inventory.resources FROM mycloud_app;
REVOKE INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER ON inventory.lifecycle_events FROM mycloud_app;

INSERT INTO iam.permissions(scope_type,permission_key,description) VALUES
 ('project','inventory.resources.create','Register a project resource and reserve its quota'),
 ('project','inventory.resources.read','Read project resource inventory and lifecycle history'),
 ('project','inventory.resources.manage','Transition project resource lifecycle state')
ON CONFLICT(scope_type,permission_key) DO NOTHING;
INSERT INTO iam.role_permissions(scope_type,role_id,permission_key)
SELECT 'project',r.id,p.permission_key FROM iam.roles r
CROSS JOIN (VALUES('inventory.resources.create'),('inventory.resources.read'),('inventory.resources.manage')) p(permission_key)
WHERE r.scope_type='project' AND r.role_key IN ('admin','developer')
ON CONFLICT DO NOTHING;
INSERT INTO iam.role_permissions(scope_type,role_id,permission_key)
SELECT 'project',r.id,'inventory.resources.read' FROM iam.roles r
WHERE r.scope_type='project' AND r.role_key = 'viewer'
ON CONFLICT DO NOTHING;

COMMENT ON TABLE inventory.resources IS 'Tenant-scoped resource registry. Quota allocation is backed by a linked quota reservation.';
COMMENT ON TABLE inventory.lifecycle_events IS 'Append-only resource lifecycle journal generated by database triggers.';

-- +goose Down
DELETE FROM iam.role_permissions WHERE scope_type='project' AND permission_key LIKE 'inventory.resources.%';
DELETE FROM iam.permissions WHERE scope_type='project' AND permission_key LIKE 'inventory.resources.%';
DROP FUNCTION IF EXISTS inventory.transition_resource(UUID,UUID,UUID,UUID,TEXT,TEXT,TEXT);
DROP TRIGGER IF EXISTS trg_inventory_resource_lifecycle_update ON inventory.resources;
DROP TRIGGER IF EXISTS trg_inventory_resource_lifecycle_insert ON inventory.resources;
DROP FUNCTION IF EXISTS inventory.record_lifecycle_event();
DROP TABLE IF EXISTS inventory.lifecycle_events;
DROP TABLE IF EXISTS inventory.resources;
DROP TABLE IF EXISTS inventory.resource_type_catalog;
DROP FUNCTION IF EXISTS app_private.can_read_inventory_resource(UUID,UUID);
DROP FUNCTION IF EXISTS app_private.can_create_inventory_resource(UUID,UUID);
DROP SCHEMA IF EXISTS inventory;
