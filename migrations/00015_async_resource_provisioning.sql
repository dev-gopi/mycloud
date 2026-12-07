-- +goose Up

-- Phase 1.9: durable, tenant-scoped asynchronous resource provisioning jobs.
-- The worker never receives direct inventory-table access. All cross-tenant
-- queue operations are exposed through narrowly-scoped SECURITY DEFINER APIs.
-- +goose StatementBegin
DO $$
BEGIN
    IF current_user <> 'mycloud_owner' THEN
        RAISE EXCEPTION 'Migration 00015 must run as mycloud_owner (current_user=%)', current_user;
    END IF;
END;
$$;
-- +goose StatementEnd

CREATE TABLE inventory.provisioning_jobs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID NOT NULL,
    project_id UUID NOT NULL,
    resource_id UUID NOT NULL,
    operation TEXT NOT NULL DEFAULT 'provision',
    status TEXT NOT NULL DEFAULT 'queued',
    attempt_count INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 8,
    available_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    locked_at TIMESTAMPTZ,
    locked_by TEXT,
    idempotency_key TEXT NOT NULL,
    last_error TEXT,
    created_by_user_id UUID NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    completed_at TIMESTAMPTZ,
    CONSTRAINT fk_provisioning_job_resource FOREIGN KEY (resource_id,organization_id,project_id)
        REFERENCES inventory.resources(id,organization_id,project_id) ON DELETE CASCADE,
    CONSTRAINT uq_provisioning_job_operation UNIQUE(resource_id,operation),
    CONSTRAINT uq_provisioning_job_idempotency UNIQUE(organization_id,project_id,idempotency_key,operation),
    CONSTRAINT ck_provisioning_job_operation CHECK(operation IN ('provision','delete')),
    CONSTRAINT ck_provisioning_job_status CHECK(status IN ('queued','running','retrying','succeeded','dead_letter')),
    CONSTRAINT ck_provisioning_job_attempts CHECK(attempt_count >= 0 AND max_attempts BETWEEN 1 AND 20),
    CONSTRAINT ck_provisioning_job_lock CHECK((status='running')=(locked_at IS NOT NULL AND locked_by IS NOT NULL)),
    CONSTRAINT ck_provisioning_job_error CHECK(last_error IS NULL OR length(last_error)<=512),
    CONSTRAINT ck_provisioning_job_idempotency CHECK(length(idempotency_key) BETWEEN 8 AND 128)
);
CREATE INDEX idx_provisioning_jobs_claim
    ON inventory.provisioning_jobs(status,available_at,created_at)
    WHERE status IN ('queued','retrying','running');
CREATE INDEX idx_provisioning_jobs_project
    ON inventory.provisioning_jobs(organization_id,project_id,created_at DESC);

ALTER TABLE inventory.provisioning_jobs ENABLE ROW LEVEL SECURITY;
ALTER TABLE inventory.provisioning_jobs FORCE ROW LEVEL SECURITY;
CREATE POLICY provisioning_jobs_owner ON inventory.provisioning_jobs
    FOR ALL TO mycloud_owner USING(TRUE) WITH CHECK(TRUE);
CREATE POLICY provisioning_jobs_select ON inventory.provisioning_jobs
    FOR SELECT TO mycloud_app
    USING(app_private.can_read_inventory_resource(organization_id,project_id));

REVOKE ALL ON inventory.provisioning_jobs FROM PUBLIC,mycloud_app,mycloud_worker,mycloud_quota_worker;
GRANT SELECT ON inventory.provisioning_jobs TO mycloud_app;

-- Backfill resources registered before Phase 1.9. Their original resource
-- idempotency key is retained so retries still resolve to the same operation.
INSERT INTO inventory.provisioning_jobs(
    organization_id,project_id,resource_id,operation,idempotency_key,created_by_user_id
)
SELECT r.organization_id,r.project_id,r.id,'provision',r.idempotency_key,r.created_by_user_id
FROM inventory.resources r
WHERE r.status IN ('pending','provisioning')
ON CONFLICT(resource_id,operation) DO NOTHING;

-- Called by the API in the same transaction that registers the resource.
-- Repeated resource-create requests safely resolve to the same durable job.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION platform.enqueue_provisioning_job(
    p_organization_id UUID,p_project_id UUID,p_resource_id UUID,
    p_actor_user_id UUID,p_idempotency_key TEXT
)
RETURNS UUID LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE v_job_id UUID;
DECLARE v_resource inventory.resources%ROWTYPE;
BEGIN
    IF p_idempotency_key IS NULL OR length(p_idempotency_key) NOT BETWEEN 8 AND 128
       OR p_actor_user_id IS DISTINCT FROM app_private.current_user_id()
       OR p_organization_id IS DISTINCT FROM app_private.current_organization_id()
       OR NOT app_private.has_project_permission(p_organization_id,p_project_id,'inventory.resources.create') THEN
        RAISE EXCEPTION 'provisioning enqueue permission denied' USING ERRCODE='42501';
    END IF;
    SELECT * INTO v_resource FROM inventory.resources
     WHERE id=p_resource_id AND organization_id=p_organization_id AND project_id=p_project_id;
    IF NOT FOUND OR v_resource.created_by_user_id <> p_actor_user_id OR v_resource.idempotency_key <> p_idempotency_key THEN
        RAISE EXCEPTION 'resource is not eligible for provisioning enqueue' USING ERRCODE='P0001';
    END IF;
    INSERT INTO inventory.provisioning_jobs(
        organization_id,project_id,resource_id,operation,idempotency_key,created_by_user_id
    ) VALUES (
        p_organization_id,p_project_id,p_resource_id,'provision',p_idempotency_key,p_actor_user_id
    )
    ON CONFLICT(resource_id,operation) DO UPDATE SET updated_at=EXCLUDED.updated_at
    RETURNING id INTO v_job_id;
    RETURN v_job_id;
END;
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION platform.enqueue_provisioning_job(UUID,UUID,UUID,UUID,TEXT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION platform.enqueue_provisioning_job(UUID,UUID,UUID,UUID,TEXT) TO mycloud_app;

-- Atomically lease due jobs. Expired leases are reclaimable, providing at-least-
-- once execution. Provider adapters MUST use job_id as their idempotency token.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION platform.claim_provisioning_jobs(
    p_worker_id TEXT,p_batch_size INTEGER,p_lease_seconds INTEGER
)
RETURNS TABLE(
    job_id UUID,organization_id UUID,project_id UUID,resource_id UUID,
    operation TEXT,attempt_count INTEGER,idempotency_key TEXT,payload JSONB
)
LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE v_job inventory.provisioning_jobs%ROWTYPE;
DECLARE v_resource inventory.resources%ROWTYPE;
BEGIN
    IF p_worker_id IS NULL OR length(p_worker_id)<1 OR length(p_worker_id)>128
       OR p_worker_id !~ '^[A-Za-z0-9._:-]+$'
       OR p_batch_size IS NULL OR p_batch_size NOT BETWEEN 1 AND 100
       OR p_lease_seconds IS NULL OR p_lease_seconds NOT BETWEEN 10 AND 3600 THEN
        RAISE EXCEPTION 'invalid provisioning worker claim arguments' USING ERRCODE='22023';
    END IF;
    FOR v_job IN
        SELECT j.* FROM inventory.provisioning_jobs j
        WHERE ((j.status IN ('queued','retrying') AND j.available_at<=statement_timestamp())
           OR (j.status='running' AND j.locked_at < statement_timestamp() - make_interval(secs=>p_lease_seconds)))
          AND j.operation IN ('provision','delete')
          AND (j.operation='provision' OR NOT EXISTS (
              SELECT 1 FROM inventory.provisioning_jobs pj
               WHERE pj.resource_id=j.resource_id AND pj.operation='provision'
                 AND pj.status IN ('queued','running','retrying')
          ))
        ORDER BY j.available_at,j.created_at,j.id
        LIMIT p_batch_size FOR UPDATE SKIP LOCKED
    LOOP
        UPDATE inventory.provisioning_jobs j
           SET status='running',attempt_count=j.attempt_count+1,
               locked_at=statement_timestamp(),locked_by=p_worker_id,updated_at=statement_timestamp()
         WHERE j.id=v_job.id RETURNING j.* INTO v_job;
        SELECT * INTO v_resource FROM inventory.resources r
         WHERE r.id=v_job.resource_id AND r.organization_id=v_job.organization_id AND r.project_id=v_job.project_id
         FOR UPDATE;
        IF NOT FOUND OR (v_job.operation='provision' AND NOT (
                v_resource.status IN ('pending','provisioning')
                OR (v_resource.status='deleting' AND v_job.attempt_count>1)
           )) OR (v_job.operation='delete' AND v_resource.status <> 'deleting') THEN
            UPDATE inventory.provisioning_jobs SET status='dead_letter',locked_at=NULL,locked_by=NULL,
                last_error='resource_not_eligible_for_provisioning',completed_at=statement_timestamp(),updated_at=statement_timestamp()
             WHERE id=v_job.id;
            CONTINUE;
        END IF;
        PERFORM set_config('mycloud.user_id',v_resource.created_by_user_id::text,true);
        PERFORM set_config('mycloud.organization_id',v_resource.organization_id::text,true);
        IF v_job.operation='provision' AND v_resource.status='pending' THEN
            UPDATE inventory.resources SET status='provisioning',updated_at=statement_timestamp()
             WHERE id=v_resource.id;
        END IF;
        job_id:=v_job.id; organization_id:=v_job.organization_id; project_id:=v_job.project_id;
        resource_id:=v_job.resource_id; operation:=v_job.operation; attempt_count:=v_job.attempt_count;
        idempotency_key:=v_job.id::text;
        payload:=jsonb_build_object(
            'resource_id',v_resource.id,'resource_type',v_resource.resource_type,
            'resource_key',v_resource.resource_key,'name',v_resource.name,
            'provider',v_resource.provider,'region',v_resource.region,
            'quantity',v_resource.quantity,'metadata',v_resource.metadata,
            'external_resource_id',v_resource.external_resource_id,'reservation_id',v_resource.reservation_id,
            'organization_id',v_resource.organization_id,'project_id',v_resource.project_id
        );
        RETURN NEXT;
    END LOOP;
END;
$$;
-- +goose StatementEnd

-- Narrow quota compensation helpers. They are callable only by the
-- mycloud_owner-owned finalizer, never by either runtime worker or the API.
-- They bind every quota mutation to the resource's own reservation and a
-- currently-running matching provisioning job.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION quotas.commit_inventory_reservation_worker(
    p_resource_id UUID,p_external_resource_id TEXT
)
RETURNS TEXT LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE v_resource inventory.resources%ROWTYPE;
DECLARE v_group quotas.reservation_groups%ROWTYPE;
DECLARE v_item RECORD;
BEGIN
    SELECT * INTO v_resource FROM inventory.resources WHERE id=p_resource_id FOR UPDATE;
    IF NOT FOUND OR NOT EXISTS (
        SELECT 1 FROM inventory.provisioning_jobs j
         WHERE j.resource_id=p_resource_id AND j.operation='provision' AND j.status='running'
    ) THEN
        RAISE EXCEPTION 'no running provisioning job for resource' USING ERRCODE='42501';
    END IF;
    SELECT * INTO v_group FROM quotas.reservation_groups
     WHERE id=v_resource.reservation_id AND organization_id=v_resource.organization_id
       AND project_id=v_resource.project_id FOR UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'resource quota reservation not found' USING ERRCODE='P0002'; END IF;
    IF v_group.status='committed' THEN RETURN 'committed'; END IF;
    IF v_group.status IN ('expired','released') THEN RETURN v_group.status; END IF;
    IF v_group.status <> 'reserved' THEN RETURN v_group.status; END IF;
    IF v_group.expires_at <= statement_timestamp() THEN
        FOR v_item IN SELECT resource_key,quantity FROM quotas.reservation_items
                      WHERE reservation_id=v_group.id ORDER BY resource_key LOOP
            UPDATE quotas.usage SET reserved=reserved-v_item.quantity,updated_at=statement_timestamp()
             WHERE resource_key=v_item.resource_key
               AND ((scope_type='organization' AND scope_id=v_resource.organization_id)
                 OR (scope_type='project' AND scope_id=v_resource.project_id));
        END LOOP;
        UPDATE quotas.reservation_groups SET status='expired',updated_at=statement_timestamp()
         WHERE id=v_group.id;
        RETURN 'expired';
    END IF;
    FOR v_item IN SELECT resource_key,quantity FROM quotas.reservation_items
                  WHERE reservation_id=v_group.id ORDER BY resource_key LOOP
        UPDATE quotas.usage SET reserved=reserved-v_item.quantity,allocated=allocated+v_item.quantity,
            updated_at=statement_timestamp()
         WHERE resource_key=v_item.resource_key
           AND ((scope_type='organization' AND scope_id=v_resource.organization_id)
             OR (scope_type='project' AND scope_id=v_resource.project_id));
    END LOOP;
    UPDATE quotas.reservation_groups SET status='committed',external_resource_id=NULLIF(p_external_resource_id,''),
        updated_at=statement_timestamp() WHERE id=v_group.id;
    RETURN 'committed';
END;
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION quotas.commit_inventory_reservation_worker(UUID,TEXT) FROM PUBLIC;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION quotas.release_inventory_reservation_worker(p_resource_id UUID)
RETURNS TEXT LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE v_resource inventory.resources%ROWTYPE;
DECLARE v_group quotas.reservation_groups%ROWTYPE;
DECLARE v_item RECORD;
BEGIN
    SELECT * INTO v_resource FROM inventory.resources WHERE id=p_resource_id FOR UPDATE;
    IF NOT FOUND OR v_resource.status <> 'deleted' OR NOT EXISTS (
        SELECT 1 FROM inventory.provisioning_jobs j
         WHERE j.resource_id=p_resource_id AND j.operation='delete' AND j.status='running'
    ) THEN
        RAISE EXCEPTION 'resource deletion is not finalized by a running delete job' USING ERRCODE='42501';
    END IF;
    SELECT * INTO v_group FROM quotas.reservation_groups
     WHERE id=v_resource.reservation_id AND organization_id=v_resource.organization_id
       AND project_id=v_resource.project_id FOR UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'resource quota reservation not found' USING ERRCODE='P0002'; END IF;
    IF v_group.status IN ('released','expired') THEN RETURN v_group.status; END IF;
    FOR v_item IN SELECT resource_key,quantity FROM quotas.reservation_items
                  WHERE reservation_id=v_group.id ORDER BY resource_key LOOP
        IF v_group.status='reserved' THEN
            UPDATE quotas.usage SET reserved=reserved-v_item.quantity,updated_at=statement_timestamp()
             WHERE resource_key=v_item.resource_key
               AND ((scope_type='organization' AND scope_id=v_resource.organization_id)
                 OR (scope_type='project' AND scope_id=v_resource.project_id));
        ELSIF v_group.status='committed' THEN
            UPDATE quotas.usage SET allocated=allocated-v_item.quantity,updated_at=statement_timestamp()
             WHERE resource_key=v_item.resource_key
               AND ((scope_type='organization' AND scope_id=v_resource.organization_id)
                 OR (scope_type='project' AND scope_id=v_resource.project_id));
        END IF;
    END LOOP;
    UPDATE quotas.reservation_groups SET status='released',updated_at=statement_timestamp()
     WHERE id=v_group.id;
    RETURN 'released';
END;
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION quotas.release_inventory_reservation_worker(UUID) FROM PUBLIC;

-- Finalize or reschedule a leased job. Permanent provisioning failures leave
-- their uncommitted reservation for the existing expiry worker; permanent
-- delete failures retain committed allocation until a later cleanup succeeds.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION platform.finish_provisioning_job(
    p_job_id UUID,p_worker_id TEXT,p_success BOOLEAN,p_external_resource_id TEXT,
    p_error TEXT,p_retryable BOOLEAN,p_retry_delay_seconds INTEGER
)
RETURNS TEXT LANGUAGE plpgsql SECURITY DEFINER SET search_path=pg_catalog AS $$
DECLARE v_job inventory.provisioning_jobs%ROWTYPE;
DECLARE v_resource inventory.resources%ROWTYPE;
DECLARE v_status TEXT;
DECLARE v_quota_status TEXT;
BEGIN
    IF p_job_id IS NULL OR p_worker_id IS NULL OR length(p_worker_id)<1 OR length(p_worker_id)>128
       OR p_worker_id !~ '^[A-Za-z0-9._:-]+$' OR p_success IS NULL OR p_retryable IS NULL THEN
        RAISE EXCEPTION 'invalid provisioning finalization arguments' USING ERRCODE='22023';
    END IF;
    SELECT * INTO v_job FROM inventory.provisioning_jobs WHERE id=p_job_id FOR UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'provisioning job not found' USING ERRCODE='P0002'; END IF;
    IF v_job.status <> 'running' OR v_job.locked_by IS DISTINCT FROM p_worker_id THEN
        RAISE EXCEPTION 'provisioning job lease is not owned by worker' USING ERRCODE='P0001';
    END IF;
    SELECT * INTO v_resource FROM inventory.resources
     WHERE id=v_job.resource_id AND organization_id=v_job.organization_id AND project_id=v_job.project_id FOR UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'provisioning resource not found' USING ERRCODE='P0002'; END IF;
    IF p_success THEN
        PERFORM set_config('mycloud.user_id',v_job.created_by_user_id::text,true);
        PERFORM set_config('mycloud.organization_id',v_resource.organization_id::text,true);
        IF v_job.operation='provision' THEN
            IF p_external_resource_id IS NULL OR length(p_external_resource_id)<1 OR length(p_external_resource_id)>256 THEN
                RAISE EXCEPTION 'successful provisioning requires external resource id' USING ERRCODE='22023';
            END IF;
            IF v_resource.status IN ('deleting','failed') THEN
                -- Preserve a concurrent delete/failure decision, but persist
                -- the provider ID so a later cleanup job can remove the object.
                UPDATE inventory.resources SET external_resource_id=p_external_resource_id,
                    updated_at=statement_timestamp() WHERE id=v_resource.id;
            ELSIF v_resource.status IN ('provisioning','active') THEN
                UPDATE inventory.resources SET status='active',external_resource_id=p_external_resource_id,
                    failure_reason=NULL,updated_at=statement_timestamp() WHERE id=v_resource.id;
            ELSE
                RAISE EXCEPTION 'resource is not in a provisionable state' USING ERRCODE='P0001';
            END IF;
            v_quota_status := quotas.commit_inventory_reservation_worker(v_resource.id,p_external_resource_id);
            IF v_quota_status <> 'committed' THEN
                -- The reservation expired or was released while the provider
                -- was working. Do not publish an unmetered resource: enqueue
                -- compensating deletion and release quota after cleanup.
                PERFORM set_config('mycloud.user_id',v_resource.created_by_user_id::text,true);
                UPDATE inventory.resources SET status='deleting',external_resource_id=p_external_resource_id,
                    failure_reason='quota_reservation_'||v_quota_status,updated_at=statement_timestamp()
                 WHERE id=v_resource.id AND status<>'deleting';
                INSERT INTO inventory.provisioning_jobs(
                    organization_id,project_id,resource_id,operation,idempotency_key,created_by_user_id
                ) VALUES (
                    v_resource.organization_id,v_resource.project_id,v_resource.id,'delete',
                    v_resource.id::text||':delete',v_resource.created_by_user_id
                ) ON CONFLICT(resource_id,operation) DO UPDATE SET
                    status='queued',attempt_count=0,available_at=statement_timestamp(),locked_at=NULL,locked_by=NULL,
                    last_error=NULL,completed_at=NULL,updated_at=statement_timestamp();
                v_status:='cleanup_queued';
            ELSE
                v_status:='succeeded';
            END IF;
        ELSE
            UPDATE inventory.resources SET status='deleted',deleted_at=statement_timestamp(),
                failure_reason=NULL,updated_at=statement_timestamp() WHERE id=v_resource.id;
            PERFORM quotas.release_inventory_reservation_worker(v_resource.id);
            v_status:='succeeded';
        END IF;
        UPDATE inventory.provisioning_jobs SET status='succeeded',locked_at=NULL,locked_by=NULL,
            last_error=NULL,completed_at=statement_timestamp(),updated_at=statement_timestamp() WHERE id=v_job.id;
    ELSIF p_retryable AND v_job.attempt_count < v_job.max_attempts THEN
        IF p_retry_delay_seconds IS NULL OR p_retry_delay_seconds NOT BETWEEN 1 AND 3600 THEN
            RAISE EXCEPTION 'invalid provisioning retry delay' USING ERRCODE='22023';
        END IF;
        UPDATE inventory.provisioning_jobs SET status='retrying',available_at=statement_timestamp()+make_interval(secs=>p_retry_delay_seconds),
            locked_at=NULL,locked_by=NULL,last_error=left(COALESCE(p_error,'provider_operation_failed'),512),updated_at=statement_timestamp()
         WHERE id=v_job.id;
        v_status:='retrying';
    ELSE
        PERFORM set_config('mycloud.user_id',v_job.created_by_user_id::text,true);
        PERFORM set_config('mycloud.organization_id',v_resource.organization_id::text,true);
        IF v_job.operation='delete' OR (v_job.operation='provision' AND v_resource.status='provisioning') THEN
            UPDATE inventory.resources SET status='failed',failure_reason=left(COALESCE(p_error,'provider_operation_failed'),512),
                updated_at=statement_timestamp() WHERE id=v_resource.id;
        END IF;
        UPDATE inventory.provisioning_jobs SET status='dead_letter',locked_at=NULL,locked_by=NULL,
            last_error=left(COALESCE(p_error,'provider_operation_failed'),512),completed_at=statement_timestamp(),updated_at=statement_timestamp()
         WHERE id=v_job.id;
        v_status:='dead_letter';
    END IF;
    RETURN v_status;
END;
$$;
-- +goose StatementEnd

-- Resource deletion is also asynchronous: the API moves the resource to
-- deleting and inserts/requeues a durable delete job in the same transaction.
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
      WHEN 'deleting' THEN p_to_status IN ('failed')
      ELSE FALSE END;
    IF NOT v_allowed THEN RAISE EXCEPTION 'invalid resource lifecycle transition' USING ERRCODE='P0001'; END IF;
    UPDATE inventory.resources SET status=p_to_status,
      external_resource_id=COALESCE(NULLIF(p_external_resource_id,''),external_resource_id),
      failure_reason=CASE WHEN p_to_status='failed' THEN NULLIF(p_failure_reason,'') ELSE NULL END,
      deleted_at=CASE WHEN p_to_status='deleted' THEN statement_timestamp() ELSE NULL END,
      updated_at=statement_timestamp()
      WHERE id=p_resource_id AND organization_id=p_organization_id AND project_id=p_project_id;
    IF p_to_status='deleting' THEN
        INSERT INTO inventory.provisioning_jobs(
            organization_id,project_id,resource_id,operation,idempotency_key,created_by_user_id
        ) VALUES (
            p_organization_id,p_project_id,p_resource_id,'delete',p_resource_id::text||':delete',p_actor_user_id
        ) ON CONFLICT(resource_id,operation) DO UPDATE SET
            status='queued',attempt_count=0,available_at=statement_timestamp(),locked_at=NULL,locked_by=NULL,
            last_error=NULL,completed_at=NULL,created_by_user_id=EXCLUDED.created_by_user_id,updated_at=statement_timestamp();
    END IF;
    RETURN p_to_status;
END;
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION inventory.transition_resource(UUID,UUID,UUID,UUID,TEXT,TEXT,TEXT) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION inventory.transition_resource(UUID,UUID,UUID,UUID,TEXT,TEXT,TEXT) TO mycloud_app;

REVOKE ALL ON FUNCTION platform.claim_provisioning_jobs(TEXT,INTEGER,INTEGER) FROM PUBLIC;
REVOKE ALL ON FUNCTION platform.finish_provisioning_job(UUID,TEXT,BOOLEAN,TEXT,TEXT,BOOLEAN,INTEGER) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION platform.claim_provisioning_jobs(TEXT,INTEGER,INTEGER) TO mycloud_worker;
GRANT EXECUTE ON FUNCTION platform.finish_provisioning_job(UUID,TEXT,BOOLEAN,TEXT,TEXT,BOOLEAN,INTEGER) TO mycloud_worker;

-- +goose Down
DROP FUNCTION IF EXISTS quotas.release_inventory_reservation_worker(UUID);
DROP FUNCTION IF EXISTS quotas.commit_inventory_reservation_worker(UUID,TEXT);
DROP FUNCTION IF EXISTS platform.finish_provisioning_job(UUID,TEXT,BOOLEAN,TEXT,TEXT,BOOLEAN,INTEGER);
DROP FUNCTION IF EXISTS platform.claim_provisioning_jobs(TEXT,INTEGER,INTEGER);
DROP FUNCTION IF EXISTS platform.enqueue_provisioning_job(UUID,UUID,UUID,UUID,TEXT);
DROP TABLE IF EXISTS inventory.provisioning_jobs;

-- Restore the Phase 1.8 synchronous lifecycle transition function.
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
