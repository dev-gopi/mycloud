-- +goose Up

-- Phase 1.6: scheduled, bounded reservation expiry for quiet tenants.
-- This migration must execute with current_user = mycloud_owner.
-- +goose StatementBegin
DO $$
BEGIN
    IF current_user <> 'mycloud_owner' THEN
        RAISE EXCEPTION
            'Migration 00012 must run as mycloud_owner (current_user=%)',
            current_user;
    END IF;
END;
$$;
-- +goose StatementEnd

-- The global worker scans only pending reservations whose TTL has elapsed.
-- Keep this partial index separate from tenant-scoped indexes so expiry stays
-- bounded as the reservation history grows.
CREATE INDEX IF NOT EXISTS idx_quota_reservation_groups_global_expiry
    ON quotas.reservation_groups (expires_at, organization_id, id)
    WHERE status = 'reserved';

-- The worker is not given direct SELECT/UPDATE access to quota tables and does
-- not impersonate a tenant administrator. This no-tenant-argument function is
-- SECURITY DEFINER-owned by mycloud_owner and only callable by mycloud_quota_worker.
-- It delegates each tenant batch to the already-reviewed expiry helper, which
-- retains its row-level locking and exactly-once counter transitions.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION quotas.expire_due_reservations_worker(
    p_batch_size INTEGER DEFAULT 250
)
RETURNS INTEGER
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
DECLARE
    v_candidate RECORD;
    v_expired INTEGER;
    v_total_expired INTEGER := 0;
    v_remaining INTEGER;
BEGIN
    IF session_user <> 'mycloud_quota_worker' THEN
        RAISE EXCEPTION 'quota expiry worker role required'
            USING ERRCODE = '42501';
    END IF;

    IF p_batch_size IS NULL OR p_batch_size < 1 OR p_batch_size > 1000 THEN
        RAISE EXCEPTION 'invalid quota expiry batch size'
            USING ERRCODE = '22023';
    END IF;

    -- Lock at most p_batch_size due reservation rows in expiry order. The
    -- partial index supports this bounded scan. SKIP LOCKED lets multiple
    -- worker replicas share the queue without waiting on one another.
    -- Group only this small candidate set by tenant, then delegate each
    -- tenant's selected count to the reviewed state-transition function.
    FOR v_candidate IN
        SELECT candidates.organization_id,
               COUNT(*)::INTEGER AS candidate_count
        FROM (
            SELECT rg.organization_id, rg.expires_at, rg.id
            FROM quotas.reservation_groups AS rg
            WHERE rg.status = 'reserved'
              AND rg.expires_at <= statement_timestamp()
            ORDER BY rg.expires_at ASC, rg.organization_id ASC, rg.id ASC
            LIMIT p_batch_size
            FOR UPDATE SKIP LOCKED
        ) AS candidates
        GROUP BY candidates.organization_id
        ORDER BY MIN(candidates.expires_at) ASC, candidates.organization_id ASC
    LOOP
        EXIT WHEN v_total_expired >= p_batch_size;

        v_remaining := p_batch_size - v_total_expired;
        v_expired := quotas.expire_due_reservations(
            v_candidate.organization_id,
            LEAST(v_candidate.candidate_count, v_remaining)
        );
        v_total_expired := v_total_expired + v_expired;
    END LOOP;

    RETURN v_total_expired;
END;
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION quotas.expire_due_reservations_worker(INTEGER)
    FROM PUBLIC, mycloud_app, mycloud_migrator, mycloud_worker, mycloud_quota_worker;
GRANT USAGE ON SCHEMA quotas TO mycloud_quota_worker;
GRANT EXECUTE ON FUNCTION quotas.expire_due_reservations_worker(INTEGER)
    TO mycloud_quota_worker;

COMMENT ON FUNCTION quotas.expire_due_reservations_worker(INTEGER) IS
    'Bounded global reservation expiry entry point. Executable only by mycloud_quota_worker; no direct quota-table access is granted.';

-- +goose Down
REVOKE ALL ON FUNCTION quotas.expire_due_reservations_worker(INTEGER)
    FROM PUBLIC, mycloud_app, mycloud_migrator, mycloud_worker, mycloud_quota_worker;
DROP FUNCTION IF EXISTS quotas.expire_due_reservations_worker(INTEGER);
DROP INDEX IF EXISTS quotas.idx_quota_reservation_groups_global_expiry;
REVOKE USAGE ON SCHEMA quotas FROM mycloud_quota_worker;
