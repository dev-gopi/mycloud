\set ON_ERROR_STOP on

-- Run as PostgreSQL superuser only when intentionally rolling back migration
-- 00019 after scripts/transfer-db-ownership.sh has assigned policy helper
-- functions to mycloud_rls. Restores function ownership to the migration owner
-- so Goose can execute the migration's Down section under mycloud_owner.
DO $$
BEGIN
    IF current_setting('is_superuser') <> 'on' THEN
        RAISE EXCEPTION 'Custom IAM policies rollback preparation requires PostgreSQL superuser';
    END IF;
    IF to_regprocedure('app_private.evaluate_iam_policies(uuid,uuid,uuid,text,text)') IS NOT NULL THEN
        EXECUTE 'ALTER FUNCTION app_private.evaluate_iam_policies(uuid, uuid, uuid, text, text) OWNER TO mycloud_owner';
    END IF;
    IF to_regprocedure('app_private.is_active_policy_user_target(uuid,uuid,uuid)') IS NOT NULL THEN
        EXECUTE 'ALTER FUNCTION app_private.is_active_policy_user_target(uuid, uuid, uuid) OWNER TO mycloud_owner';
    END IF;
END
$$;
