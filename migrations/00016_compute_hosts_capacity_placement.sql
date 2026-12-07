-- +goose Up

-- Phase 2.1: tenant-owned compute host registry, signed heartbeat credentials,
-- capacity telemetry, durable per-resource reservations and deterministic placement.
-- Host fleets are organization-dedicated in this first scheduling release.
-- +goose StatementBegin
DO $$
BEGIN
    IF current_user <> 'mycloud_owner' THEN
        RAISE EXCEPTION 'Migration 00016 must run as mycloud_owner (current_user=%)', current_user;
    END IF;
END;
$$;
-- +goose StatementEnd

CREATE SCHEMA IF NOT EXISTS compute;
REVOKE ALL ON SCHEMA compute FROM PUBLIC;
GRANT USAGE ON SCHEMA compute TO mycloud_app, mycloud_worker;

INSERT INTO iam.permissions(scope_type,permission_key,description) VALUES
 ('organization','compute.hosts.read','List compute hosts and their capacity'),
 ('organization','compute.hosts.manage','Register, drain and disable organization compute hosts')
ON CONFLICT(scope_type,permission_key) DO NOTHING;

INSERT INTO iam.role_permissions(scope_type,role_id,permission_key)
SELECT 'organization',r.id,p.permission_key
FROM iam.roles r
JOIN iam.permissions p ON p.scope_type='organization'
WHERE r.scope_type='organization' AND r.role_key IN ('owner','admin')
  AND p.permission_key IN ('compute.hosts.read','compute.hosts.manage')
ON CONFLICT DO NOTHING;

CREATE TABLE compute.hosts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID NOT NULL REFERENCES tenancy.organizations(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    region TEXT NOT NULL,
    agent_url TEXT NOT NULL,
    agent_server_name TEXT NOT NULL,
    credential_hash BYTEA NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK(status IN ('pending','online','offline','draining','disabled')),
    last_heartbeat_at TIMESTAMPTZ,
    created_by_user_id UUID NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    CONSTRAINT uq_compute_host_org_name UNIQUE(organization_id,name),
    CONSTRAINT uq_compute_host_id_org UNIQUE(id,organization_id),
    CONSTRAINT ck_compute_host_name CHECK(name ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$'),
    CONSTRAINT ck_compute_host_region CHECK(region ~ '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$'),
    CONSTRAINT ck_compute_host_agent_url CHECK(agent_url ~ '^https://[^/@?#]+/?$' AND length(agent_url)<=512),
    CONSTRAINT ck_compute_host_server_name CHECK(agent_server_name ~ '^[A-Za-z0-9][A-Za-z0-9.-]{0,252}[A-Za-z0-9]$'),
    CONSTRAINT ck_compute_host_credential_hash CHECK(octet_length(credential_hash)=32)
);
CREATE INDEX idx_compute_hosts_org_region_status ON compute.hosts(organization_id,region,status,last_heartbeat_at DESC);

CREATE TABLE compute.host_capacity_snapshots (
    host_id UUID PRIMARY KEY,
    organization_id UUID NOT NULL,
    total_vcpus INTEGER NOT NULL CHECK(total_vcpus BETWEEN 1 AND 4096),
    available_vcpus INTEGER NOT NULL CHECK(available_vcpus BETWEEN 0 AND total_vcpus),
    total_memory_mib BIGINT NOT NULL CHECK(total_memory_mib BETWEEN 256 AND 16777216),
    available_memory_mib BIGINT NOT NULL CHECK(available_memory_mib BETWEEN 0 AND total_memory_mib),
    total_disk_gib BIGINT NOT NULL CHECK(total_disk_gib BETWEEN 1 AND 10000000),
    available_disk_gib BIGINT NOT NULL CHECK(available_disk_gib BETWEEN 0 AND total_disk_gib),
    reported_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    FOREIGN KEY(host_id,organization_id) REFERENCES compute.hosts(id,organization_id) ON DELETE CASCADE
);

CREATE TABLE compute.host_capacity_reservations (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    host_id UUID NOT NULL,
    organization_id UUID NOT NULL,
    project_id UUID NOT NULL,
    resource_id UUID NOT NULL,
    job_id UUID NOT NULL,
    vcpus INTEGER NOT NULL CHECK(vcpus BETWEEN 1 AND 4096),
    memory_mib BIGINT NOT NULL CHECK(memory_mib BETWEEN 1 AND 16777216),
    disk_gib BIGINT NOT NULL CHECK(disk_gib BETWEEN 1 AND 10000000),
    status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active','released')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    FOREIGN KEY(host_id,organization_id) REFERENCES compute.hosts(id,organization_id) ON DELETE RESTRICT,
    FOREIGN KEY(organization_id,project_id) REFERENCES tenancy.projects(organization_id,id) ON DELETE CASCADE,
    FOREIGN KEY(resource_id,organization_id,project_id)
        REFERENCES inventory.resources(id,organization_id,project_id) ON DELETE CASCADE,
    FOREIGN KEY(job_id) REFERENCES inventory.provisioning_jobs(id) ON DELETE CASCADE,
    CONSTRAINT uq_compute_reservation_resource UNIQUE(resource_id)
);
CREATE INDEX idx_compute_reservations_host_active ON compute.host_capacity_reservations(host_id,status)
    WHERE status='active';
CREATE INDEX idx_compute_reservations_org_project ON compute.host_capacity_reservations(organization_id,project_id,status);

-- Runtime RLS policies use narrow SECURITY DEFINER predicates. The
-- underlying has_organization_permission helper is intentionally executable
-- only by mycloud_owner, never directly by the API role.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_read_compute_hosts(target_organization_id UUID)
RETURNS BOOLEAN LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog AS $$
    SELECT target_organization_id=app_private.current_organization_id()
       AND (app_private.has_organization_permission(target_organization_id,'compute.hosts.read')
         OR app_private.has_organization_permission(target_organization_id,'compute.hosts.manage'));
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_manage_compute_hosts(target_organization_id UUID)
RETURNS BOOLEAN LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog AS $$
    SELECT target_organization_id=app_private.current_organization_id()
       AND app_private.has_organization_permission(target_organization_id,'compute.hosts.manage');
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_read_compute_capacity(
    target_organization_id UUID,target_host_id UUID
)
RETURNS BOOLEAN LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog AS $$
    SELECT target_organization_id=app_private.current_organization_id()
       AND app_private.can_read_compute_hosts(target_organization_id)
       AND EXISTS(SELECT 1 FROM compute.hosts h
                   WHERE h.id=target_host_id AND h.organization_id=target_organization_id);
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION app_private.can_read_compute_hosts(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_manage_compute_hosts(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_read_compute_capacity(UUID,UUID) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_private.can_read_compute_hosts(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_manage_compute_hosts(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_read_compute_capacity(UUID,UUID) TO mycloud_app;

ALTER TABLE compute.hosts ENABLE ROW LEVEL SECURITY;
ALTER TABLE compute.hosts FORCE ROW LEVEL SECURITY;
CREATE POLICY compute_hosts_owner ON compute.hosts FOR ALL TO mycloud_owner USING(TRUE) WITH CHECK(TRUE);
CREATE POLICY compute_hosts_select ON compute.hosts FOR SELECT TO mycloud_app
    USING(app_private.can_read_compute_hosts(organization_id));
CREATE POLICY compute_hosts_insert ON compute.hosts FOR INSERT TO mycloud_app
    WITH CHECK(organization_id=app_private.current_organization_id()
      AND created_by_user_id=app_private.current_user_id()
      AND app_private.can_manage_compute_hosts(organization_id)
      AND status='pending');
CREATE POLICY compute_hosts_update ON compute.hosts FOR UPDATE TO mycloud_app
    USING(app_private.can_manage_compute_hosts(organization_id))
    WITH CHECK(app_private.can_manage_compute_hosts(organization_id));

ALTER TABLE compute.host_capacity_snapshots ENABLE ROW LEVEL SECURITY;
ALTER TABLE compute.host_capacity_snapshots FORCE ROW LEVEL SECURITY;
CREATE POLICY compute_host_capacity_owner ON compute.host_capacity_snapshots FOR ALL TO mycloud_owner USING(TRUE) WITH CHECK(TRUE);
CREATE POLICY compute_host_capacity_select ON compute.host_capacity_snapshots FOR SELECT TO mycloud_app
    USING(app_private.can_read_compute_capacity(
        compute.host_capacity_snapshots.organization_id,
        compute.host_capacity_snapshots.host_id));

ALTER TABLE compute.host_capacity_reservations ENABLE ROW LEVEL SECURITY;
ALTER TABLE compute.host_capacity_reservations FORCE ROW LEVEL SECURITY;
CREATE POLICY compute_host_reservations_owner ON compute.host_capacity_reservations FOR ALL TO mycloud_owner USING(TRUE) WITH CHECK(TRUE);

-- The API never reads the enrollment-token digest. Keep it outside the
-- column-level SELECT grant even though the repository selects host metadata.
REVOKE SELECT ON compute.hosts FROM mycloud_app;
GRANT SELECT(id,organization_id,name,region,agent_url,agent_server_name,status,last_heartbeat_at,created_at,updated_at)
    ON compute.hosts TO mycloud_app;
GRANT SELECT ON compute.host_capacity_snapshots TO mycloud_app;
GRANT INSERT(organization_id,name,region,agent_url,agent_server_name,credential_hash,created_by_user_id)
    ON compute.hosts TO mycloud_app;
GRANT UPDATE(status,updated_at) ON compute.hosts TO mycloud_app;
REVOKE ALL ON compute.host_capacity_reservations FROM PUBLIC,mycloud_app,mycloud_worker;

-- Agent credentials are SHA-256 hashes of 256-bit random one-time enrollment
-- tokens. The raw token is returned only by the registration API.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION compute.report_host_heartbeat(
    p_host_id UUID,p_credential_hash BYTEA,p_total_vcpus INTEGER,p_available_vcpus INTEGER,
    p_total_memory_mib BIGINT,p_available_memory_mib BIGINT,p_total_disk_gib BIGINT,p_available_disk_gib BIGINT
)
RETURNS BOOLEAN LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE v_org UUID;
BEGIN
    IF p_host_id IS NULL OR p_credential_hash IS NULL OR octet_length(p_credential_hash)<>32
       OR p_total_vcpus NOT BETWEEN 1 AND 4096 OR p_available_vcpus NOT BETWEEN 0 AND p_total_vcpus
       OR p_total_memory_mib NOT BETWEEN 256 AND 16777216
       OR p_available_memory_mib NOT BETWEEN 0 AND p_total_memory_mib
       OR p_total_disk_gib NOT BETWEEN 1 AND 10000000
       OR p_available_disk_gib NOT BETWEEN 0 AND p_total_disk_gib THEN
        RAISE EXCEPTION 'invalid compute host heartbeat' USING ERRCODE='22023';
    END IF;
    UPDATE compute.hosts h SET
        status=CASE WHEN h.status IN ('pending','offline') THEN 'online' ELSE h.status END,
        last_heartbeat_at=statement_timestamp(),updated_at=statement_timestamp()
    WHERE h.id=p_host_id AND h.credential_hash=p_credential_hash AND h.status<>'disabled'
    RETURNING h.organization_id INTO v_org;
    IF NOT FOUND THEN RETURN FALSE; END IF;
    INSERT INTO compute.host_capacity_snapshots(
        host_id,organization_id,total_vcpus,available_vcpus,total_memory_mib,available_memory_mib,
        total_disk_gib,available_disk_gib,reported_at
    ) VALUES(
        p_host_id,v_org,p_total_vcpus,p_available_vcpus,p_total_memory_mib,p_available_memory_mib,
        p_total_disk_gib,p_available_disk_gib,statement_timestamp()
    ) ON CONFLICT(host_id) DO UPDATE SET
        total_vcpus=EXCLUDED.total_vcpus,available_vcpus=EXCLUDED.available_vcpus,
        total_memory_mib=EXCLUDED.total_memory_mib,available_memory_mib=EXCLUDED.available_memory_mib,
        total_disk_gib=EXCLUDED.total_disk_gib,available_disk_gib=EXCLUDED.available_disk_gib,
        reported_at=EXCLUDED.reported_at;
    RETURN TRUE;
END;
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION compute.report_host_heartbeat(UUID,BYTEA,INTEGER,INTEGER,BIGINT,BIGINT,BIGINT,BIGINT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION compute.report_host_heartbeat(UUID,BYTEA,INTEGER,INTEGER,BIGINT,BIGINT,BIGINT,BIGINT) TO mycloud_app;

-- The reservation function holds the host row lock while checking and writing
-- capacity, preventing two concurrent workers from over-allocating one host.
-- Existing resource reservations are sticky across retries and delete jobs:
-- once a VM may exist on a host, retries must return to that same host.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION compute.resolve_provisioning_placement(
    p_job_id UUID,p_worker_id TEXT,p_vcpus INTEGER,p_memory_mib BIGINT,p_disk_gib BIGINT
)
RETURNS TABLE(placement_found BOOLEAN,capacity_available BOOLEAN,host_id UUID,region TEXT,agent_url TEXT,agent_server_name TEXT)
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE v_job inventory.provisioning_jobs%ROWTYPE;
DECLARE v_resource inventory.resources%ROWTYPE;
DECLARE v_existing compute.host_capacity_reservations%ROWTYPE;
DECLARE v_candidate RECORD;
BEGIN
    IF session_user <> 'mycloud_worker' THEN
        RAISE EXCEPTION 'compute placement is reserved for the provisioning worker' USING ERRCODE='42501';
    END IF;
    IF p_job_id IS NULL OR p_worker_id IS NULL OR p_worker_id !~ '^[A-Za-z0-9._:-]{1,128}$' THEN
        RAISE EXCEPTION 'invalid compute placement request' USING ERRCODE='22023';
    END IF;
    SELECT * INTO v_job FROM inventory.provisioning_jobs j
     WHERE j.id=p_job_id AND j.status='running' AND j.locked_by=p_worker_id FOR UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'provisioning job lease is not owned by worker' USING ERRCODE='42501'; END IF;
    SELECT * INTO v_resource FROM inventory.resources r
     WHERE r.id=v_job.resource_id AND r.organization_id=v_job.organization_id AND r.project_id=v_job.project_id;
    IF NOT FOUND OR v_resource.provider<>'libvirt' THEN
        RETURN QUERY SELECT FALSE,TRUE,NULL::UUID,NULL::TEXT,NULL::TEXT,NULL::TEXT;
        RETURN;
    END IF;
    IF v_job.operation='delete' THEN
        SELECT * INTO v_existing FROM compute.host_capacity_reservations cr
         WHERE cr.resource_id=v_resource.id AND cr.status='active';
        IF NOT FOUND THEN
            RETURN QUERY SELECT FALSE,TRUE,NULL::UUID,NULL::TEXT,NULL::TEXT,NULL::TEXT;
            RETURN;
        END IF;
        RETURN QUERY SELECT TRUE,TRUE,h.id,h.region,h.agent_url,h.agent_server_name
          FROM compute.hosts h WHERE h.id=v_existing.host_id AND h.organization_id=v_existing.organization_id;
        RETURN;
    END IF;
    IF v_job.operation<>'provision' OR p_vcpus NOT BETWEEN 1 AND 4096
       OR p_memory_mib NOT BETWEEN 1 AND 16777216 OR p_disk_gib NOT BETWEEN 1 AND 10000000 THEN
        RAISE EXCEPTION 'invalid compute resource requirements' USING ERRCODE='22023';
    END IF;
    SELECT * INTO v_existing FROM compute.host_capacity_reservations cr
     WHERE cr.resource_id=v_resource.id AND cr.status='active';
    IF FOUND THEN
        RETURN QUERY SELECT TRUE,TRUE,h.id,h.region,h.agent_url,h.agent_server_name
          FROM compute.hosts h WHERE h.id=v_existing.host_id AND h.organization_id=v_existing.organization_id;
        RETURN;
    END IF;

    FOR v_candidate IN
        SELECT h.id,h.organization_id,h.region,h.agent_url,h.agent_server_name,
               c.available_vcpus-COALESCE(reserved.vcpus,0) AS free_vcpus,
               LEAST(c.available_memory_mib,c.total_memory_mib-COALESCE(reserved.memory_mib,0)) AS free_memory_mib,
               LEAST(c.available_disk_gib,c.total_disk_gib-COALESCE(reserved.disk_gib,0)) AS free_disk_gib
        FROM compute.hosts h
        JOIN compute.host_capacity_snapshots c ON c.host_id=h.id AND c.organization_id=h.organization_id
        LEFT JOIN LATERAL (
            SELECT COALESCE(sum(cr.vcpus),0)::INTEGER AS vcpus,
                   COALESCE(sum(cr.memory_mib),0)::BIGINT AS memory_mib,
                   COALESCE(sum(cr.disk_gib),0)::BIGINT AS disk_gib
            FROM compute.host_capacity_reservations cr WHERE cr.host_id=h.id AND cr.status='active'
        ) reserved ON TRUE
        WHERE h.organization_id=v_resource.organization_id AND h.region=v_resource.region AND h.status='online'
          AND h.last_heartbeat_at>=statement_timestamp()-interval '90 seconds'
          AND c.reported_at>=statement_timestamp()-interval '90 seconds'
          AND c.available_vcpus-COALESCE(reserved.vcpus,0)>=p_vcpus
          AND LEAST(c.available_memory_mib,c.total_memory_mib-COALESCE(reserved.memory_mib,0))>=p_memory_mib
          AND LEAST(c.available_disk_gib,c.total_disk_gib-COALESCE(reserved.disk_gib,0))>=p_disk_gib
        ORDER BY (c.available_vcpus-COALESCE(reserved.vcpus,0)-p_vcpus),
                 (LEAST(c.available_memory_mib,c.total_memory_mib-COALESCE(reserved.memory_mib,0))-p_memory_mib),
                 (LEAST(c.available_disk_gib,c.total_disk_gib-COALESCE(reserved.disk_gib,0))-p_disk_gib),h.id
        FOR UPDATE OF h SKIP LOCKED
    LOOP
        INSERT INTO compute.host_capacity_reservations(
            host_id,organization_id,project_id,resource_id,job_id,vcpus,memory_mib,disk_gib,status
        ) VALUES(
            v_candidate.id,v_resource.organization_id,v_resource.project_id,v_resource.id,v_job.id,
            p_vcpus,p_memory_mib,p_disk_gib,'active'
        ) ON CONFLICT(resource_id) DO NOTHING;
        IF FOUND THEN
            RETURN QUERY SELECT TRUE,TRUE,v_candidate.id,v_candidate.region,v_candidate.agent_url,v_candidate.agent_server_name;
            RETURN;
        END IF;
        SELECT * INTO v_existing FROM compute.host_capacity_reservations cr
         WHERE cr.resource_id=v_resource.id AND cr.status='active';
        IF FOUND THEN
            RETURN QUERY SELECT TRUE,TRUE,h.id,h.region,h.agent_url,h.agent_server_name
              FROM compute.hosts h WHERE h.id=v_existing.host_id AND h.organization_id=v_existing.organization_id;
            RETURN;
        END IF;
    END LOOP;
    RETURN QUERY SELECT FALSE,FALSE,NULL::UUID,NULL::TEXT,NULL::TEXT,NULL::TEXT;
END;
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION compute.resolve_provisioning_placement(UUID,TEXT,INTEGER,BIGINT,BIGINT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION compute.resolve_provisioning_placement(UUID,TEXT,INTEGER,BIGINT,BIGINT) TO mycloud_worker;

-- Free capacity only when a provision is permanently dead-lettered or a delete
-- has succeeded. Retrying jobs keep their original host reservation.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION compute.release_capacity_after_job_finalization()
RETURNS TRIGGER LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
BEGIN
    IF NEW.status IS DISTINCT FROM OLD.status THEN
        IF (NEW.operation='provision' AND NEW.status='dead_letter')
           OR (NEW.operation='delete' AND NEW.status='succeeded') THEN
            UPDATE compute.host_capacity_reservations
               SET status='released',updated_at=statement_timestamp()
             WHERE resource_id=NEW.resource_id AND status='active';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION compute.release_capacity_after_job_finalization() FROM PUBLIC;
CREATE TRIGGER trg_compute_release_capacity_after_job_finalization
AFTER UPDATE OF status ON inventory.provisioning_jobs
FOR EACH ROW EXECUTE FUNCTION compute.release_capacity_after_job_finalization();

-- +goose Down
DROP TRIGGER IF EXISTS trg_compute_release_capacity_after_job_finalization ON inventory.provisioning_jobs;
DROP FUNCTION IF EXISTS compute.release_capacity_after_job_finalization();
DROP FUNCTION IF EXISTS compute.resolve_provisioning_placement(UUID,TEXT,INTEGER,BIGINT,BIGINT);
DROP FUNCTION IF EXISTS compute.report_host_heartbeat(UUID,BYTEA,INTEGER,INTEGER,BIGINT,BIGINT,BIGINT,BIGINT);
DROP TABLE IF EXISTS compute.host_capacity_reservations;
DROP TABLE IF EXISTS compute.host_capacity_snapshots;
DROP TABLE IF EXISTS compute.hosts;
DROP FUNCTION IF EXISTS app_private.can_read_compute_capacity(UUID,UUID);
DROP FUNCTION IF EXISTS app_private.can_manage_compute_hosts(UUID);
DROP FUNCTION IF EXISTS app_private.can_read_compute_hosts(UUID);
DROP SCHEMA IF EXISTS compute;
DELETE FROM iam.role_permissions WHERE scope_type='organization' AND permission_key IN ('compute.hosts.read','compute.hosts.manage');
DELETE FROM iam.permissions WHERE scope_type='organization' AND permission_key IN ('compute.hosts.read','compute.hosts.manage');
