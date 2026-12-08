
\set ON_ERROR_STOP on

BEGIN;

-- This transfer must run as the PostgreSQL administrator
-- while connected to the MyCloud database.
DO $$
BEGIN
    IF current_database() <> 'mycloud' THEN
        RAISE EXCEPTION 'Must connect to database mycloud';
    END IF;

    IF current_setting('is_superuser') <> 'on' THEN
        RAISE EXCEPTION 'Ownership transfer requires a PostgreSQL superuser';
    END IF;

    IF EXISTS (
        SELECT 1
        FROM pg_database
        WHERE datdba = 'mycloud_app'::regrole
          AND datname <> current_database()
    ) THEN
        RAISE EXCEPTION
            'mycloud_app owns another database; inspect ownership before proceeding';
    END IF;

    IF EXISTS (
        SELECT 1
        FROM pg_tablespace
        WHERE spcowner = 'mycloud_app'::regrole
    ) THEN
        RAISE EXCEPTION
            'mycloud_app owns a tablespace; inspect ownership before proceeding';
    END IF;
END
$$;

-- The migration login must not be able to SET ROLE to the
-- RLS BYPASS helper role through mycloud_owner.
REVOKE mycloud_rls FROM mycloud_owner;

-- Transfer the MyCloud database and all objects owned by
-- mycloud_app to the non-login owner role.
REASSIGN OWNED BY mycloud_app TO mycloud_owner;

-- Authorization and RLS predicate functions execute with the
-- tightly restricted BYPASSRLS helper role, which has narrow SELECT grants.
ALTER FUNCTION app_private.has_organization_permission(uuid, text)
    OWNER TO mycloud_rls;

ALTER FUNCTION app_private.has_project_permission(uuid, uuid, text)
    OWNER TO mycloud_rls;

ALTER FUNCTION app_private.is_active_organization_member(uuid)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.is_active_organization_member_for_project(uuid, uuid, uuid)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.is_organization_creator(uuid)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.can_manage_organization(uuid)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.can_update_organization(uuid)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.is_invitation_recipient(uuid, text)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.matches_invitation_recipient_identity(text, bytea)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.can_accept_invitation(uuid, uuid)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.can_accept_invitation_role(uuid, uuid, uuid)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.has_current_invitation_token_for_organization(uuid)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.is_project_creator(uuid, uuid)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.can_manage_project_members(uuid, uuid)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.can_manage_organization_role_bindings(uuid)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.can_manage_organization_role_binding(uuid, uuid)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.can_invite_organization_role(uuid, uuid)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.can_manage_project_role_bindings(uuid, uuid)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.is_current_invitation(uuid, uuid, text, bytea)
    OWNER TO mycloud_rls;
ALTER FUNCTION app_private.guard_invitation_recipient_update()
    OWNER TO mycloud_rls;

DO $$
BEGIN
    IF to_regclass('inventory.provisioning_job_events') IS NOT NULL THEN
        EXECUTE 'ALTER TABLE inventory.provisioning_job_events OWNER TO mycloud_owner';
    END IF;
    IF to_regprocedure('inventory.capture_provisioning_job_event()') IS NOT NULL THEN
        EXECUTE 'ALTER FUNCTION inventory.capture_provisioning_job_event() OWNER TO mycloud_owner';
    END IF;
END
$$;

DO $$
BEGIN
    IF to_regprocedure('app_private.evaluate_iam_policies(uuid,uuid,uuid,text,text)') IS NOT NULL THEN
        EXECUTE 'ALTER FUNCTION app_private.evaluate_iam_policies(uuid, uuid, uuid, text, text) OWNER TO mycloud_rls';
    END IF;
    IF to_regprocedure('app_private.is_active_policy_user_target(uuid,uuid,uuid)') IS NOT NULL THEN
        EXECUTE 'ALTER FUNCTION app_private.is_active_policy_user_target(uuid, uuid, uuid) OWNER TO mycloud_rls';
    END IF;
END
$$;

-- Grant the RLS helper only the schema access and reads
-- required by the SECURITY DEFINER predicate functions.
GRANT USAGE ON SCHEMA
    app_private, identity, tenancy, iam
TO mycloud_rls;

GRANT SELECT ON
    tenancy.organizations,
    tenancy.organization_memberships,
    tenancy.project_memberships,
    tenancy.projects,
    tenancy.invitations,
    iam.roles,
    iam.role_bindings,
    iam.role_permissions
TO mycloud_rls;

DO $$
BEGIN
    IF to_regclass('iam.policies') IS NOT NULL THEN
        EXECUTE 'GRANT SELECT ON iam.policies, iam.policy_bindings TO mycloud_rls';
    END IF;
END
$$;

-- Even the BYPASSRLS helper receives only the identity fields its audited
-- predicates consume. It never needs OIDC issuer/subject or profile names.
REVOKE SELECT ON identity.users FROM mycloud_rls;
REVOKE SELECT (
    id, issuer, subject, email, email_verified, display_name, status,
    last_authenticated_at, created_at, updated_at
) ON identity.users FROM mycloud_rls;
GRANT SELECT (id, email, email_verified, status)
ON identity.users TO mycloud_rls;

GRANT EXECUTE ON FUNCTION app_private.current_user_id()
    TO mycloud_rls;
GRANT EXECUTE ON FUNCTION app_private.current_invitation_token_hash()
    TO mycloud_rls;

DO $$
BEGIN
    IF to_regprocedure('app_private.evaluate_iam_policies(uuid,uuid,uuid,text,text)') IS NOT NULL THEN
        EXECUTE 'GRANT EXECUTE ON FUNCTION app_private.evaluate_iam_policies(uuid, uuid, uuid, text, text) TO mycloud_app';
    END IF;
    IF to_regprocedure('app_private.is_active_policy_user_target(uuid,uuid,uuid)') IS NOT NULL THEN
        EXECUTE 'GRANT EXECUTE ON FUNCTION app_private.is_active_policy_user_target(uuid, uuid, uuid) TO mycloud_app';
    END IF;
END
$$;

-- The project and image policy functions execute as mycloud_owner.
-- They need permission to invoke the helper functions and read current_organization_id.
GRANT EXECUTE ON FUNCTION
    app_private.current_organization_id(),
    app_private.has_organization_permission(uuid, text),
    app_private.has_project_permission(uuid, uuid, text)
TO mycloud_owner;

-- The API can invoke policy functions but cannot directly
-- invoke the lower-level RLS-bypass helpers.
REVOKE ALL ON FUNCTION
    app_private.has_organization_permission(uuid, text),
    app_private.has_project_permission(uuid, uuid, text)
FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker;

GRANT EXECUTE ON FUNCTION
    app_private.can_create_project(uuid),
    app_private.can_read_project(uuid, uuid),
    app_private.can_update_project(uuid, uuid),
    app_private.can_delete_project(uuid, uuid)
TO mycloud_app;

-- Database privileges: no public access, no runtime CREATE,
-- and no runtime temporary tables.
REVOKE ALL PRIVILEGES ON DATABASE mycloud
    FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker, mycloud_migrator;

GRANT CONNECT ON DATABASE mycloud
    TO mycloud_app, mycloud_worker, mycloud_quota_worker, mycloud_migrator;

-- Schemas available to the API.
GRANT USAGE ON SCHEMA
    audit, iam, identity, platform, tenancy, app_private, inventory, compute
TO mycloud_app;

-- Schemas available to the outbox worker.
GRANT USAGE ON SCHEMA platform, tenancy, app_private, compute
TO mycloud_worker;

-- The migration owner needs public schema access for the
-- existing Goose version table and future migration tooling.
GRANT USAGE, CREATE ON SCHEMA public TO mycloud_owner;

REVOKE CREATE ON SCHEMA
    audit, iam, identity, platform, tenancy, app_private, quotas, metering, inventory, compute
FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker, mycloud_rls;

REVOKE CREATE ON SCHEMA public
FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker;

-- ------------------------------------------------------------
-- API: identity
-- The API synchronizes OIDC-authenticated identity fields only. It must not
-- be able to change account status, issuer/subject identity, primary key, or
-- creation timestamps through a broad table-level INSERT/UPDATE grant.
-- SELECT remains table-wide because identity lookup and tenant predicates
-- resolve local users by issuer/subject and need verified profile fields.
-- ------------------------------------------------------------
REVOKE SELECT, INSERT, UPDATE ON identity.users FROM mycloud_app;
REVOKE SELECT (
    id, issuer, subject, email, email_verified, display_name, status,
    last_authenticated_at, created_at, updated_at
) ON identity.users FROM mycloud_app;
REVOKE INSERT (
    id, issuer, subject, email, email_verified, display_name, status,
    last_authenticated_at, created_at, updated_at
) ON identity.users FROM mycloud_app;
REVOKE UPDATE (
    id, issuer, subject, email, email_verified, display_name, status,
    last_authenticated_at, created_at, updated_at
) ON identity.users FROM mycloud_app;

-- The API reads only columns used by the identity synchronizer and tenant
-- membership views. The global identity table is intentionally not tenant-RLS
-- scoped, so do not grant table-wide SELECT.
GRANT SELECT (
    id, issuer, subject, email, email_verified, display_name, status
) ON identity.users TO mycloud_app;
GRANT INSERT (
    issuer,
    subject,
    email,
    email_verified,
    display_name,
    last_authenticated_at
) ON identity.users TO mycloud_app;
GRANT UPDATE (
    email,
    email_verified,
    display_name,
    last_authenticated_at,
    updated_at
) ON identity.users TO mycloud_app;

-- ------------------------------------------------------------
-- API: tenancy
-- ------------------------------------------------------------
GRANT SELECT, INSERT, UPDATE ON tenancy.organizations TO mycloud_app;

GRANT SELECT, INSERT, UPDATE, DELETE
ON tenancy.organization_memberships TO mycloud_app;

GRANT SELECT, INSERT, UPDATE, DELETE
ON tenancy.project_memberships TO mycloud_app;

GRANT SELECT, INSERT, UPDATE, DELETE
ON tenancy.projects TO mycloud_app;

GRANT SELECT, INSERT, UPDATE
ON tenancy.invitations TO mycloud_app;

-- ------------------------------------------------------------
-- API: IAM
-- System catalogs are read-only to the runtime API.
-- Only role bindings are mutable.
-- ------------------------------------------------------------
GRANT SELECT ON
    iam.permissions,
    iam.roles,
    iam.role_permissions
TO mycloud_app;

GRANT SELECT, INSERT, UPDATE, DELETE
ON iam.role_bindings TO mycloud_app;

DO $$
BEGIN
    IF to_regclass('iam.policies') IS NOT NULL THEN
        EXECUTE 'GRANT SELECT, INSERT, UPDATE, DELETE ON iam.policies, iam.policy_bindings TO mycloud_app';
    END IF;
END
$$;

-- ------------------------------------------------------------
-- API: audit and platform
-- ------------------------------------------------------------
GRANT SELECT, INSERT ON audit.events TO mycloud_app;

-- API writes queue events; the worker claims and updates them.
GRANT INSERT ON platform.outbox_events TO mycloud_app;

GRANT SELECT, INSERT, UPDATE
ON platform.rate_limit_buckets TO mycloud_app;

GRANT SELECT ON platform.settings TO mycloud_app;

-- ------------------------------------------------------------
-- Worker: outbox processing and invitation validation
-- ------------------------------------------------------------
GRANT SELECT, UPDATE
ON platform.outbox_events TO mycloud_worker;

-- The worker validates invitations only through a narrow SECURITY DEFINER
-- predicate. It has no direct read access to tenant invitation/organization rows.
REVOKE SELECT ON tenancy.invitations, tenancy.organizations FROM PUBLIC, mycloud_worker;
GRANT EXECUTE ON FUNCTION
    app_private.is_current_invitation(uuid, uuid, text, bytea)
TO mycloud_worker;

-- Audit mutation trigger function is not a runtime API.
REVOKE ALL ON FUNCTION audit.reject_event_mutation()
FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker;

-- ------------------------------------------------------------
-- Final safety assertions
-- ------------------------------------------------------------
DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM pg_class
        WHERE relowner = 'mycloud_app'::regrole
    ) THEN
        RAISE EXCEPTION 'Some database relations remain owned by mycloud_app';
    END IF;

    IF EXISTS (
        SELECT 1
        FROM pg_namespace
        WHERE nspowner = 'mycloud_app'::regrole
    ) THEN
        RAISE EXCEPTION 'Some schemas remain owned by mycloud_app';
    END IF;

    IF (
        SELECT datdba
        FROM pg_database
        WHERE datname = current_database()
    ) <> 'mycloud_owner'::regrole THEN
        RAISE EXCEPTION 'Database owner transfer failed';
    END IF;

    IF NOT EXISTS (
        SELECT 1
        FROM pg_roles
        WHERE rolname = 'mycloud_quota_worker'
          AND rolcanlogin = TRUE
          AND rolinherit = FALSE
          AND rolsuper = FALSE
          AND rolcreaterole = FALSE
          AND rolcreatedb = FALSE
          AND rolreplication = FALSE
          AND rolbypassrls = FALSE
    ) THEN
        RAISE EXCEPTION 'mycloud_quota_worker must remain a NOINHERIT least-privilege login';
    END IF;
    IF NOT EXISTS (
        SELECT 1
        FROM pg_roles
        WHERE rolname = 'mycloud_rls'
          AND rolcanlogin = FALSE
          AND rolsuper = FALSE
          AND rolcreaterole = FALSE
          AND rolcreatedb = FALSE
          AND rolbypassrls = TRUE
    ) THEN
        RAISE EXCEPTION 'mycloud_rls must remain NOLOGIN, non-superuser and BYPASSRLS';
    END IF;

    IF pg_has_role('mycloud_owner', 'mycloud_rls', 'SET')
       OR pg_has_role('mycloud_migrator', 'mycloud_rls', 'SET')
       OR pg_has_role('mycloud_app', 'mycloud_rls', 'SET')
       OR pg_has_role('mycloud_worker', 'mycloud_rls', 'SET')
       OR pg_has_role('mycloud_quota_worker', 'mycloud_rls', 'SET') THEN
        RAISE EXCEPTION 'A database owner, migration or runtime role can SET ROLE mycloud_rls';
    END IF;

    IF EXISTS (
        SELECT 1
        FROM pg_proc p
        JOIN pg_namespace n ON n.oid = p.pronamespace
        WHERE n.nspname = 'app_private'
          AND p.proname = ANY (ARRAY[
              'has_organization_permission',
              'has_project_permission',
              'is_active_organization_member',
              'is_active_organization_member_for_project',
              'is_organization_creator',
              'can_manage_organization',
              'can_update_organization',
              'is_invitation_recipient',
              'matches_invitation_recipient_identity',
              'can_accept_invitation',
              'can_accept_invitation_role',
              'has_current_invitation_token_for_organization',
              'is_project_creator',
              'can_manage_project_members',
              'can_manage_organization_role_bindings',
              'can_manage_organization_role_binding',
              'can_invite_organization_role',
              'can_manage_project_role_bindings',
              'is_current_invitation',
              'guard_invitation_recipient_update'
          ])
          AND (p.proowner <> 'mycloud_rls'::regrole
               OR NOT p.prosecdef
               OR array_position(p.proconfig, 'search_path=pg_catalog') IS NULL)
    ) THEN
        RAISE EXCEPTION 'A SECURITY DEFINER authorization helper has an unexpected owner or security mode';
    END IF;

    -- Invitation extension must remain owned by mycloud_owner.
    -- The original can_invite_organization_role stays owned by mycloud_rls;
    -- migrations must not attempt to replace that BYPASSRLS-owned function.
    IF to_regprocedure('app_private.can_invite_security_auditor(uuid,uuid)') IS NOT NULL
       AND NOT EXISTS (
           SELECT 1
           FROM pg_proc p
           JOIN pg_namespace n ON n.oid = p.pronamespace
           WHERE n.nspname = 'app_private'
             AND p.proname = 'can_invite_security_auditor'
             AND p.proowner = 'mycloud_owner'::regrole
             AND p.prosecdef
             AND array_position(p.proconfig, 'search_path=pg_catalog') IS NOT NULL
       ) THEN
        RAISE EXCEPTION 'can_invite_security_auditor must be a fixed-search-path SECURITY DEFINER owned by mycloud_owner';
    END IF;

    -- Metering adds one narrow app_private SECURITY DEFINER predicate.
    -- It must remain owned by mycloud_owner, not the BYPASSRLS helper role.
    IF to_regprocedure('app_private.can_ingest_project_usage(uuid,uuid)') IS NOT NULL
       AND NOT EXISTS (
           SELECT 1
           FROM pg_proc p
           JOIN pg_namespace n ON n.oid = p.pronamespace
           WHERE n.nspname = 'app_private'
             AND p.proname = 'can_ingest_project_usage'
             AND p.proowner = 'mycloud_owner'::regrole
             AND p.prosecdef
             AND array_position(p.proconfig, 'search_path=pg_catalog') IS NOT NULL
       ) THEN
        RAISE EXCEPTION 'can_ingest_project_usage must be a fixed-search-path SECURITY DEFINER owned by mycloud_owner';
    END IF;

    -- Metering is append-only for the API. Projection tables are writable only
    -- by the migration-owned SECURITY DEFINER trigger, never by runtime roles.
    IF to_regclass('metering.usage_events') IS NOT NULL THEN
        IF has_table_privilege('mycloud_app', 'metering.metric_catalog', 'INSERT')
           OR has_table_privilege('mycloud_app', 'metering.metric_catalog', 'UPDATE')
           OR has_table_privilege('mycloud_app', 'metering.metric_catalog', 'DELETE')
           OR has_table_privilege('mycloud_app', 'metering.metric_catalog', 'TRUNCATE') THEN
            RAISE EXCEPTION 'mycloud_app must not modify the metering metric catalogue';
        END IF;
        IF has_table_privilege('mycloud_app', 'metering.usage_events', 'UPDATE')
           OR has_table_privilege('mycloud_app', 'metering.usage_events', 'DELETE')
           OR has_table_privilege('mycloud_app', 'metering.usage_events', 'TRUNCATE') THEN
            RAISE EXCEPTION 'mycloud_app must not mutate or truncate metering usage events';
        END IF;
        IF has_table_privilege('mycloud_app', 'metering.usage_hourly', 'INSERT')
           OR has_table_privilege('mycloud_app', 'metering.usage_hourly', 'UPDATE')
           OR has_table_privilege('mycloud_app', 'metering.usage_hourly', 'DELETE')
           OR has_table_privilege('mycloud_app', 'metering.usage_hourly', 'TRUNCATE')
           OR has_table_privilege('mycloud_app', 'metering.current_usage', 'INSERT')
           OR has_table_privilege('mycloud_app', 'metering.current_usage', 'UPDATE')
           OR has_table_privilege('mycloud_app', 'metering.current_usage', 'DELETE')
           OR has_table_privilege('mycloud_app', 'metering.current_usage', 'TRUNCATE') THEN
            RAISE EXCEPTION 'mycloud_app must not mutate derived metering projections';
        END IF;
        IF to_regprocedure('metering.apply_usage_event_projection()') IS NOT NULL
           AND NOT EXISTS (
               SELECT 1
               FROM pg_proc p
               JOIN pg_namespace n ON n.oid = p.pronamespace
               WHERE n.nspname = 'metering'
                 AND p.proname = 'apply_usage_event_projection'
                 AND p.proowner = 'mycloud_owner'::regrole
                 AND p.prosecdef
                 AND array_position(p.proconfig, 'search_path=pg_catalog') IS NOT NULL
           ) THEN
            RAISE EXCEPTION 'metering projection trigger must be fixed-search-path SECURITY DEFINER owned by mycloud_owner';
        END IF;
        IF has_schema_privilege('mycloud_worker', 'metering', 'USAGE')
           OR has_schema_privilege('mycloud_quota_worker', 'metering', 'USAGE') THEN
            RAISE EXCEPTION 'background workers must not have direct metering schema access';
        END IF;
    END IF;

    -- Inventory transition and RLS predicates must remain fixed-path
    -- SECURITY DEFINER functions owned by the non-login object owner.
    IF to_regprocedure('inventory.transition_resource(uuid,uuid,uuid,uuid,text,text,text)') IS NOT NULL
       AND NOT EXISTS (
           SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
           WHERE n.nspname='inventory' AND p.proname='transition_resource'
             AND p.proowner='mycloud_owner'::regrole AND p.prosecdef
             AND array_position(p.proconfig,'search_path=pg_catalog') IS NOT NULL
       ) THEN
        RAISE EXCEPTION 'inventory.transition_resource must be fixed-search-path SECURITY DEFINER owned by mycloud_owner';
    END IF;
    IF to_regprocedure('inventory.record_lifecycle_event()') IS NOT NULL
       AND NOT EXISTS (
           SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
           WHERE n.nspname='inventory' AND p.proname='record_lifecycle_event'
             AND p.proowner='mycloud_owner'::regrole AND p.prosecdef
             AND array_position(p.proconfig,'search_path=pg_catalog') IS NOT NULL
       ) THEN
        RAISE EXCEPTION 'inventory.record_lifecycle_event must be fixed-search-path SECURITY DEFINER owned by mycloud_owner';
    END IF;
    -- Provisioning queue functions are the only inventory control-plane surface
    -- exposed to the worker. The worker receives EXECUTE, never table access.
    IF to_regprocedure('platform.enqueue_provisioning_job(uuid,uuid,uuid,uuid,text)') IS NOT NULL
       AND NOT EXISTS (
           SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
           WHERE n.nspname='platform' AND p.proname='enqueue_provisioning_job'
             AND p.proowner='mycloud_owner'::regrole AND p.prosecdef
             AND array_position(p.proconfig,'search_path=pg_catalog') IS NOT NULL
       ) THEN
        RAISE EXCEPTION 'platform.enqueue_provisioning_job must be fixed-path SECURITY DEFINER owned by mycloud_owner';
    END IF;
    IF to_regprocedure('platform.claim_provisioning_jobs(text,integer,integer)') IS NOT NULL
       AND NOT EXISTS (
           SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
           WHERE n.nspname='platform' AND p.proname='claim_provisioning_jobs'
             AND p.proowner='mycloud_owner'::regrole AND p.prosecdef
             AND array_position(p.proconfig,'search_path=pg_catalog') IS NOT NULL
       ) THEN
        RAISE EXCEPTION 'platform.claim_provisioning_jobs must be fixed-path SECURITY DEFINER owned by mycloud_owner';
    END IF;
    IF to_regprocedure('platform.finish_provisioning_job(uuid,text,boolean,text,text,boolean,integer)') IS NOT NULL
       AND NOT EXISTS (
           SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
           WHERE n.nspname='platform' AND p.proname='finish_provisioning_job'
             AND p.proowner='mycloud_owner'::regrole AND p.prosecdef
             AND array_position(p.proconfig,'search_path=pg_catalog') IS NOT NULL
       ) THEN
        RAISE EXCEPTION 'platform.finish_provisioning_job must be fixed-path SECURITY DEFINER owned by mycloud_owner';
    END IF;
    IF to_regprocedure('quotas.commit_inventory_reservation_worker(uuid,text)') IS NOT NULL
       AND NOT EXISTS (
           SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
           WHERE n.nspname='quotas' AND p.proname='commit_inventory_reservation_worker'
             AND p.proowner='mycloud_owner'::regrole AND p.prosecdef
             AND array_position(p.proconfig,'search_path=pg_catalog') IS NOT NULL
       ) THEN
        RAISE EXCEPTION 'quota provisioning commit helper must be fixed-path SECURITY DEFINER owned by mycloud_owner';
    END IF;
    IF to_regprocedure('quotas.release_inventory_reservation_worker(uuid)') IS NOT NULL
       AND NOT EXISTS (
           SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
           WHERE n.nspname='quotas' AND p.proname='release_inventory_reservation_worker'
             AND p.proowner='mycloud_owner'::regrole AND p.prosecdef
             AND array_position(p.proconfig,'search_path=pg_catalog') IS NOT NULL
       ) THEN
        RAISE EXCEPTION 'quota provisioning release helper must be fixed-path SECURITY DEFINER owned by mycloud_owner';
    END IF;

    IF to_regclass('inventory.provisioning_job_events') IS NOT NULL THEN
        IF (SELECT pg_get_userbyid(c.relowner) FROM pg_class c WHERE c.oid='inventory.provisioning_job_events'::regclass) <> 'mycloud_owner' THEN
            RAISE EXCEPTION 'inventory.provisioning_job_events must be owned by mycloud_owner';
        END IF;
        IF NOT has_table_privilege('mycloud_app','inventory.provisioning_job_events','SELECT')
           OR has_table_privilege('mycloud_app','inventory.provisioning_job_events','INSERT')
           OR has_table_privilege('mycloud_app','inventory.provisioning_job_events','UPDATE')
           OR has_table_privilege('mycloud_app','inventory.provisioning_job_events','DELETE')
           OR has_table_privilege('mycloud_worker','inventory.provisioning_job_events','SELECT')
           OR has_table_privilege('mycloud_worker','inventory.provisioning_job_events','INSERT')
           OR has_table_privilege('mycloud_worker','inventory.provisioning_job_events','UPDATE')
           OR has_table_privilege('mycloud_worker','inventory.provisioning_job_events','DELETE') THEN
            RAISE EXCEPTION 'operation event history must be read-only for the API and inaccessible to workers';
        END IF;
        IF (SELECT pg_get_userbyid(p.proowner) FROM pg_proc p WHERE p.oid='inventory.capture_provisioning_job_event()'::regprocedure) <> 'mycloud_owner'
           OR NOT (SELECT p.prosecdef AND p.proconfig @> ARRAY['search_path=pg_catalog'] FROM pg_proc p WHERE p.oid='inventory.capture_provisioning_job_event()'::regprocedure) THEN
            RAISE EXCEPTION 'inventory.capture_provisioning_job_event must be fixed-path SECURITY DEFINER owned by mycloud_owner';
        END IF;
    END IF;

    IF to_regclass('inventory.provisioning_jobs') IS NOT NULL THEN
        IF has_schema_privilege('mycloud_worker','inventory','USAGE')
           OR has_table_privilege('mycloud_worker','inventory.provisioning_jobs','SELECT')
           OR has_table_privilege('mycloud_worker','inventory.provisioning_jobs','INSERT')
           OR has_table_privilege('mycloud_worker','inventory.provisioning_jobs','UPDATE')
           OR has_table_privilege('mycloud_worker','inventory.provisioning_jobs','DELETE') THEN
            RAISE EXCEPTION 'mycloud_worker must use provisioning SECURITY DEFINER functions only';
        END IF;
        IF has_table_privilege('mycloud_app','inventory.provisioning_jobs','INSERT')
           OR has_table_privilege('mycloud_app','inventory.provisioning_jobs','UPDATE')
           OR has_table_privilege('mycloud_app','inventory.provisioning_jobs','DELETE') THEN
            RAISE EXCEPTION 'mycloud_app may read provisioning jobs but must enqueue only through the SECURITY DEFINER function';
        END IF;
        IF has_function_privilege('mycloud_worker','platform.enqueue_provisioning_job(uuid,uuid,uuid,uuid,text)','EXECUTE') THEN
            RAISE EXCEPTION 'mycloud_worker must not enqueue provisioning jobs';
        END IF;
        IF has_function_privilege('mycloud_worker','quotas.commit_inventory_reservation_worker(uuid,text)','EXECUTE')
           OR has_function_privilege('mycloud_worker','quotas.release_inventory_reservation_worker(uuid)','EXECUTE')
           OR has_function_privilege('mycloud_app','quotas.commit_inventory_reservation_worker(uuid,text)','EXECUTE')
           OR has_function_privilege('mycloud_app','quotas.release_inventory_reservation_worker(uuid)','EXECUTE') THEN
            RAISE EXCEPTION 'runtime roles must not call inventory quota compensation helpers directly';
        END IF;
        IF NOT has_function_privilege('mycloud_worker','platform.claim_provisioning_jobs(text,integer,integer)','EXECUTE')
           OR NOT has_function_privilege('mycloud_worker','platform.finish_provisioning_job(uuid,text,boolean,text,text,boolean,integer)','EXECUTE') THEN
            RAISE EXCEPTION 'mycloud_worker is missing provisioning queue function privileges';
        END IF;
    END IF;

    IF to_regprocedure('app_private.can_create_inventory_resource(uuid,uuid)') IS NOT NULL
       AND (NOT EXISTS (
           SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
           WHERE n.nspname='app_private' AND p.proname='can_create_inventory_resource'
             AND p.proowner='mycloud_owner'::regrole AND p.prosecdef
             AND array_position(p.proconfig,'search_path=pg_catalog') IS NOT NULL
       ) OR NOT EXISTS (
           SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
           WHERE n.nspname='app_private' AND p.proname='can_read_inventory_resource'
             AND p.proowner='mycloud_owner'::regrole AND p.prosecdef
             AND array_position(p.proconfig,'search_path=pg_catalog') IS NOT NULL
       )) THEN
        RAISE EXCEPTION 'inventory RLS predicates must be fixed-search-path SECURITY DEFINER owned by mycloud_owner';
    END IF;
    -- Compute controls: runtime access is limited to host metadata,
    -- authenticated heartbeat, and a single worker placement function.
    IF to_regclass('compute.hosts') IS NOT NULL THEN
        IF NOT has_schema_privilege('mycloud_app','compute','USAGE')
           OR NOT has_schema_privilege('mycloud_worker','compute','USAGE') THEN
            RAISE EXCEPTION 'API and provisioning worker require compute schema usage';
        END IF;
        IF has_table_privilege('mycloud_worker','compute.hosts','SELECT')
           OR has_column_privilege('mycloud_app','compute.hosts','credential_hash','SELECT')
           OR has_table_privilege('mycloud_worker','compute.host_capacity_snapshots','SELECT')
           OR has_table_privilege('mycloud_worker','compute.host_capacity_reservations','SELECT')
           OR has_table_privilege('mycloud_app','compute.host_capacity_reservations','SELECT')
           OR has_table_privilege('mycloud_app','compute.host_capacity_reservations','INSERT') THEN
            RAISE EXCEPTION 'runtime roles must not directly read or mutate compute capacity reservations';
        END IF;
        IF NOT has_function_privilege('mycloud_app','compute.report_host_heartbeat(uuid,bytea,integer,integer,bigint,bigint,bigint,bigint)','EXECUTE')
           OR NOT has_function_privilege('mycloud_worker','compute.resolve_provisioning_placement(uuid,text,integer,bigint,bigint)','EXECUTE') THEN
            RAISE EXCEPTION 'compute heartbeat or placement function grants are missing';
        END IF;
        IF has_function_privilege('mycloud_worker','compute.report_host_heartbeat(uuid,bytea,integer,integer,bigint,bigint,bigint,bigint)','EXECUTE')
           OR has_function_privilege('mycloud_app','compute.resolve_provisioning_placement(uuid,text,integer,bigint,bigint)','EXECUTE') THEN
            RAISE EXCEPTION 'compute heartbeat and placement function grants are over-broad';
        END IF;
        IF EXISTS (
            SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
            WHERE n.nspname='compute'
              AND p.proname IN ('report_host_heartbeat','resolve_provisioning_placement','release_capacity_after_job_finalization')
              AND (p.proowner <> 'mycloud_owner'::regrole OR NOT p.prosecdef
                   OR array_position(p.proconfig,'search_path=pg_catalog') IS NULL)
        ) THEN
            RAISE EXCEPTION 'compute SECURITY DEFINER functions must be fixed-path and owned by mycloud_owner';
        END IF;
        IF NOT has_function_privilege('mycloud_app','app_private.can_read_compute_hosts(uuid)','EXECUTE')
           OR NOT has_function_privilege('mycloud_app','app_private.can_manage_compute_hosts(uuid)','EXECUTE')
           OR NOT has_function_privilege('mycloud_app','app_private.can_read_compute_capacity(uuid,uuid)','EXECUTE') THEN
            RAISE EXCEPTION 'compute RLS predicate grants are missing from mycloud_app';
        END IF;
        IF EXISTS (
            SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
            WHERE n.nspname='app_private'
              AND p.proname IN ('can_read_compute_hosts','can_manage_compute_hosts','can_read_compute_capacity')
              AND (p.proowner <> 'mycloud_owner'::regrole OR NOT p.prosecdef
                   OR array_position(p.proconfig,'search_path=pg_catalog') IS NULL)
        ) THEN
            RAISE EXCEPTION 'compute RLS predicates must be fixed-path SECURITY DEFINER owned by mycloud_owner';
        END IF;
        IF has_function_privilege('mycloud_worker','app_private.can_read_compute_hosts(uuid)','EXECUTE')
           OR has_function_privilege('mycloud_worker','app_private.can_manage_compute_hosts(uuid)','EXECUTE')
           OR has_function_privilege('mycloud_worker','app_private.can_read_compute_capacity(uuid,uuid)','EXECUTE') THEN
            RAISE EXCEPTION 'compute RLS predicates must not be exposed to worker roles';
        END IF;
    END IF;

    IF to_regclass('inventory.resources') IS NOT NULL THEN
        IF has_schema_privilege('mycloud_worker','inventory','USAGE')
           OR has_schema_privilege('mycloud_quota_worker','inventory','USAGE') THEN
            RAISE EXCEPTION 'background workers must not have direct inventory schema access';
        END IF;
        IF has_table_privilege('mycloud_app','inventory.resource_type_catalog','INSERT')
           OR has_table_privilege('mycloud_app','inventory.resource_type_catalog','UPDATE')
           OR has_table_privilege('mycloud_app','inventory.resource_type_catalog','DELETE')
           OR has_table_privilege('mycloud_app','inventory.resources','UPDATE')
           OR has_table_privilege('mycloud_app','inventory.resources','DELETE')
           OR has_table_privilege('mycloud_app','inventory.lifecycle_events','INSERT')
           OR has_table_privilege('mycloud_app','inventory.lifecycle_events','UPDATE')
           OR has_table_privilege('mycloud_app','inventory.lifecycle_events','DELETE') THEN
            RAISE EXCEPTION 'mycloud_app must not directly mutate inventory lifecycle state or history';
        END IF;
    END IF;

    IF has_table_privilege('mycloud_app', 'iam.role_permissions', 'UPDATE') THEN
        RAISE EXCEPTION 'mycloud_app must not UPDATE the IAM permission catalog';
    END IF;
    IF to_regprocedure('app_private.is_active_policy_user_target(uuid,uuid,uuid)') IS NOT NULL THEN
        IF NOT has_function_privilege('mycloud_app', 'app_private.is_active_policy_user_target(uuid,uuid,uuid)', 'EXECUTE') THEN
            RAISE EXCEPTION 'mycloud_app is missing the policy principal validation function grant';
        END IF;
        IF has_function_privilege('mycloud_worker', 'app_private.is_active_policy_user_target(uuid,uuid,uuid)', 'EXECUTE')
           OR has_function_privilege('mycloud_quota_worker', 'app_private.is_active_policy_user_target(uuid,uuid,uuid)', 'EXECUTE') THEN
            RAISE EXCEPTION 'background workers must not execute policy principal validation';
        END IF;
        IF NOT EXISTS (
            SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
            WHERE n.nspname='app_private' AND p.proname='is_active_policy_user_target'
              AND p.proowner='mycloud_rls'::regrole AND p.prosecdef
              AND array_position(p.proconfig,'search_path=pg_catalog') IS NOT NULL
        ) THEN
            RAISE EXCEPTION 'policy principal validation must be fixed-path SECURITY DEFINER owned by mycloud_rls';
        END IF;
    END IF;

    IF to_regprocedure('app_private.evaluate_iam_policies(uuid,uuid,uuid,text,text)') IS NOT NULL THEN
        IF NOT has_function_privilege('mycloud_app', 'app_private.evaluate_iam_policies(uuid,uuid,uuid,text,text)', 'EXECUTE') THEN
            RAISE EXCEPTION 'mycloud_app is missing the IAM policy evaluation function grant';
        END IF;
        IF has_function_privilege('mycloud_worker', 'app_private.evaluate_iam_policies(uuid,uuid,uuid,text,text)', 'EXECUTE')
           OR has_function_privilege('mycloud_quota_worker', 'app_private.evaluate_iam_policies(uuid,uuid,uuid,text,text)', 'EXECUTE') THEN
            RAISE EXCEPTION 'background workers must not execute IAM policy evaluation';
        END IF;
        IF NOT EXISTS (
            SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace
            WHERE n.nspname='app_private' AND p.proname='evaluate_iam_policies'
              AND p.proowner='mycloud_rls'::regrole AND p.prosecdef
              AND array_position(p.proconfig,'search_path=pg_catalog') IS NOT NULL
        ) THEN
            RAISE EXCEPTION 'IAM policy evaluation must be fixed-path SECURITY DEFINER owned by mycloud_rls';
        END IF;
        IF NOT has_table_privilege('mycloud_rls', 'iam.policies', 'SELECT')
           OR NOT has_table_privilege('mycloud_rls', 'iam.policy_bindings', 'SELECT') THEN
            RAISE EXCEPTION 'mycloud_rls is missing IAM policy metadata read grants';
        END IF;
    END IF;

    IF has_table_privilege('mycloud_rls', 'identity.users', 'SELECT') THEN
        RAISE EXCEPTION 'mycloud_rls must use column-level identity read privileges';
    END IF;
    IF NOT has_column_privilege('mycloud_rls', 'identity.users', 'id', 'SELECT')
       OR NOT has_column_privilege('mycloud_rls', 'identity.users', 'email', 'SELECT')
       OR NOT has_column_privilege('mycloud_rls', 'identity.users', 'email_verified', 'SELECT')
       OR NOT has_column_privilege('mycloud_rls', 'identity.users', 'status', 'SELECT') THEN
        RAISE EXCEPTION 'mycloud_rls is missing a required identity helper read column privilege';
    END IF;
    IF has_column_privilege('mycloud_rls', 'identity.users', 'issuer', 'SELECT')
       OR has_column_privilege('mycloud_rls', 'identity.users', 'subject', 'SELECT')
       OR has_column_privilege('mycloud_rls', 'identity.users', 'display_name', 'SELECT')
       OR has_column_privilege('mycloud_rls', 'identity.users', 'last_authenticated_at', 'SELECT')
       OR has_column_privilege('mycloud_rls', 'identity.users', 'created_at', 'SELECT')
       OR has_column_privilege('mycloud_rls', 'identity.users', 'updated_at', 'SELECT') THEN
        RAISE EXCEPTION 'mycloud_rls has unnecessary identity read column privileges';
    END IF;

    IF has_table_privilege('mycloud_app', 'identity.users', 'SELECT')
       OR has_table_privilege('mycloud_app', 'identity.users', 'INSERT')
       OR has_table_privilege('mycloud_app', 'identity.users', 'UPDATE') THEN
        RAISE EXCEPTION 'mycloud_app must use column-level SELECT/INSERT/UPDATE privileges on identity.users';
    END IF;

    IF NOT has_column_privilege('mycloud_app', 'identity.users', 'id', 'SELECT')
       OR NOT has_column_privilege('mycloud_app', 'identity.users', 'issuer', 'SELECT')
       OR NOT has_column_privilege('mycloud_app', 'identity.users', 'subject', 'SELECT')
       OR NOT has_column_privilege('mycloud_app', 'identity.users', 'email', 'SELECT')
       OR NOT has_column_privilege('mycloud_app', 'identity.users', 'email_verified', 'SELECT')
       OR NOT has_column_privilege('mycloud_app', 'identity.users', 'display_name', 'SELECT')
       OR NOT has_column_privilege('mycloud_app', 'identity.users', 'status', 'SELECT') THEN
        RAISE EXCEPTION 'mycloud_app is missing a required identity read column privilege';
    END IF;

    IF has_column_privilege('mycloud_app', 'identity.users', 'created_at', 'SELECT')
       OR has_column_privilege('mycloud_app', 'identity.users', 'updated_at', 'SELECT')
       OR has_column_privilege('mycloud_app', 'identity.users', 'last_authenticated_at', 'SELECT') THEN
        RAISE EXCEPTION 'mycloud_app has unnecessary identity timestamp read privileges';
    END IF;

    IF has_column_privilege('mycloud_app', 'identity.users', 'status', 'UPDATE')
       OR has_column_privilege('mycloud_app', 'identity.users', 'issuer', 'UPDATE')
       OR has_column_privilege('mycloud_app', 'identity.users', 'subject', 'UPDATE') THEN
        RAISE EXCEPTION 'mycloud_app must not modify identity status or immutable OIDC subject fields';
    END IF;

    IF NOT has_column_privilege('mycloud_app', 'identity.users', 'issuer', 'INSERT')
       OR NOT has_column_privilege('mycloud_app', 'identity.users', 'subject', 'INSERT')
       OR NOT has_column_privilege('mycloud_app', 'identity.users', 'email', 'INSERT')
       OR NOT has_column_privilege('mycloud_app', 'identity.users', 'email_verified', 'INSERT')
       OR NOT has_column_privilege('mycloud_app', 'identity.users', 'display_name', 'INSERT')
       OR NOT has_column_privilege('mycloud_app', 'identity.users', 'last_authenticated_at', 'INSERT') THEN
        RAISE EXCEPTION 'mycloud_app is missing the identity INSERT column privileges';
    END IF;

    IF has_column_privilege('mycloud_app', 'identity.users', 'id', 'INSERT')
       OR has_column_privilege('mycloud_app', 'identity.users', 'status', 'INSERT')
       OR has_column_privilege('mycloud_app', 'identity.users', 'created_at', 'INSERT')
       OR has_column_privilege('mycloud_app', 'identity.users', 'updated_at', 'INSERT') THEN
        RAISE EXCEPTION 'mycloud_app has unnecessary identity INSERT column privileges';
    END IF;

    IF NOT has_column_privilege('mycloud_app', 'identity.users', 'email', 'UPDATE')
       OR NOT has_column_privilege('mycloud_app', 'identity.users', 'email_verified', 'UPDATE')
       OR NOT has_column_privilege('mycloud_app', 'identity.users', 'display_name', 'UPDATE')
       OR NOT has_column_privilege('mycloud_app', 'identity.users', 'last_authenticated_at', 'UPDATE')
       OR NOT has_column_privilege('mycloud_app', 'identity.users', 'updated_at', 'UPDATE') THEN
        RAISE EXCEPTION 'mycloud_app is missing the identity UPDATE column privileges';
    END IF;

    IF has_column_privilege('mycloud_app', 'identity.users', 'id', 'UPDATE')
       OR has_column_privilege('mycloud_app', 'identity.users', 'created_at', 'UPDATE') THEN
        RAISE EXCEPTION 'mycloud_app has unnecessary identity UPDATE column privileges';
    END IF;

    IF has_table_privilege('mycloud_worker', 'tenancy.invitations', 'SELECT') THEN
        RAISE EXCEPTION 'mycloud_worker must not directly SELECT invitations';
    END IF;
    IF has_table_privilege('mycloud_quota_worker', 'quotas.reservation_groups', 'SELECT')
       OR has_table_privilege('mycloud_quota_worker', 'quotas.reservation_groups', 'INSERT')
       OR has_table_privilege('mycloud_quota_worker', 'quotas.reservation_groups', 'UPDATE')
       OR has_table_privilege('mycloud_quota_worker', 'quotas.reservation_groups', 'DELETE')
       OR has_table_privilege('mycloud_worker', 'quotas.reservation_groups', 'SELECT')
       OR has_table_privilege('mycloud_worker', 'quotas.reservation_groups', 'UPDATE') THEN
        RAISE EXCEPTION 'Quota and outbox worker roles must not directly access quota tables';
    END IF;
    IF to_regclass('images.catalog') IS NOT NULL THEN
        IF NOT has_function_privilege('mycloud_owner', 'app_private.current_organization_id()', 'EXECUTE') THEN
            RAISE EXCEPTION 'mycloud_owner is missing EXECUTE on app_private.current_organization_id()';
        END IF;
        IF NOT has_schema_privilege('mycloud_app', 'images', 'USAGE') THEN
            RAISE EXCEPTION 'mycloud_app is missing USAGE on images schema';
        END IF;
        IF has_schema_privilege('mycloud_worker', 'images', 'USAGE')
           OR has_schema_privilege('mycloud_quota_worker', 'images', 'USAGE') THEN
            RAISE EXCEPTION 'background workers must not access images schema';
        END IF;
        IF NOT has_function_privilege('mycloud_app', 'app_private.can_read_images(uuid)', 'EXECUTE')
           OR NOT has_function_privilege('mycloud_app', 'app_private.can_manage_images(uuid)', 'EXECUTE') THEN
            RAISE EXCEPTION 'image catalogue RLS predicate grants are missing from mycloud_app';
        END IF;
        IF EXISTS (
            SELECT 1 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
            WHERE n.nspname = 'app_private'
              AND p.proname IN ('can_read_images', 'can_manage_images')
              AND (p.proowner <> 'mycloud_owner'::regrole OR NOT p.prosecdef
                   OR array_position(p.proconfig, 'search_path=pg_catalog') IS NULL)
        ) THEN
            RAISE EXCEPTION 'image RLS predicates must be fixed-path SECURITY DEFINER owned by mycloud_owner';
        END IF;
        IF has_table_privilege('mycloud_app', 'images.catalog', 'DELETE')
           OR has_table_privilege('mycloud_app', 'images.catalog', 'UPDATE')
           OR has_table_privilege('mycloud_app', 'images.versions', 'DELETE')
           OR has_column_privilege('mycloud_app', 'images.versions', 'sha256_digest', 'UPDATE')
           OR has_column_privilege('mycloud_app', 'images.versions', 'size_bytes', 'UPDATE') THEN
            RAISE EXCEPTION 'mycloud_app must not delete images or mutate immutable version fields';
        END IF;
    END IF;

    IF has_table_privilege('mycloud_worker', 'tenancy.organizations', 'SELECT') THEN
        RAISE EXCEPTION 'mycloud_worker must not directly SELECT organizations';
    END IF;
END
$$;

COMMIT;
