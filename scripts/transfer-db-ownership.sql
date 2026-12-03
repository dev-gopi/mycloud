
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

-- The two authorization lookup functions must execute with
-- the tightly restricted BYPASSRLS role.
ALTER FUNCTION app_private.has_organization_permission(uuid, text)
    OWNER TO mycloud_rls;

ALTER FUNCTION app_private.has_project_permission(uuid, uuid, text)
    OWNER TO mycloud_rls;

-- Grant the RLS helper only the schema access and reads
-- required by those two functions.
GRANT USAGE ON SCHEMA
    app_private, identity, tenancy, iam
TO mycloud_rls;

GRANT SELECT ON
    identity.users,
    tenancy.organizations,
    tenancy.organization_memberships,
    tenancy.project_memberships,
    iam.role_bindings,
    iam.role_permissions
TO mycloud_rls;

GRANT EXECUTE ON FUNCTION app_private.current_user_id()
    TO mycloud_rls;

-- The project policy functions execute as mycloud_owner.
-- They need permission to invoke the two helper functions.
GRANT EXECUTE ON FUNCTION
    app_private.has_organization_permission(uuid, text),
    app_private.has_project_permission(uuid, uuid, text)
TO mycloud_owner;

-- The API can invoke policy functions but cannot directly
-- invoke the lower-level RLS-bypass helpers.
REVOKE ALL ON FUNCTION
    app_private.has_organization_permission(uuid, text),
    app_private.has_project_permission(uuid, uuid, text)
FROM PUBLIC, mycloud_app, mycloud_worker;

GRANT EXECUTE ON FUNCTION
    app_private.can_create_project(uuid),
    app_private.can_read_project(uuid, uuid),
    app_private.can_update_project(uuid, uuid),
    app_private.can_delete_project(uuid, uuid)
TO mycloud_app;

-- Database privileges: no public access, no runtime CREATE,
-- and no runtime temporary tables.
REVOKE ALL PRIVILEGES ON DATABASE mycloud
    FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_migrator;

GRANT CONNECT ON DATABASE mycloud
    TO mycloud_app, mycloud_worker, mycloud_migrator;

-- Schemas available to the API.
GRANT USAGE ON SCHEMA
    audit, iam, identity, platform, tenancy, app_private
TO mycloud_app;

-- Schemas available to the outbox worker.
GRANT USAGE ON SCHEMA platform, tenancy
TO mycloud_worker;

-- The migration owner needs public schema access for the
-- existing Goose version table and future migration tooling.
GRANT USAGE, CREATE ON SCHEMA public TO mycloud_owner;

REVOKE CREATE ON SCHEMA
    audit, iam, identity, platform, tenancy, app_private
FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_rls;

REVOKE CREATE ON SCHEMA public
FROM PUBLIC, mycloud_app, mycloud_worker;

-- ------------------------------------------------------------
-- API: identity
-- ------------------------------------------------------------
GRANT SELECT, INSERT, UPDATE ON identity.users TO mycloud_app;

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

GRANT SELECT
ON tenancy.invitations, tenancy.organizations
TO mycloud_worker;

-- Audit mutation trigger function is not a runtime API.
REVOKE ALL ON FUNCTION audit.reject_event_mutation()
FROM PUBLIC, mycloud_app, mycloud_worker;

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

    IF pg_has_role('mycloud_owner', 'mycloud_rls', 'SET') THEN
        RAISE EXCEPTION 'mycloud_owner can still SET ROLE mycloud_rls';
    END IF;
END
$$;

COMMIT;
