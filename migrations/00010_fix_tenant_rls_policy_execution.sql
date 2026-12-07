-- +goose Up

-- Tenant RLS policy execution corrective migration.
-- This migration must run with current_user = mycloud_owner so the narrow
-- SECURITY DEFINER wrapper is owned by the non-login owner role.
-- +goose StatementBegin
DO $$
BEGIN
    IF current_user <> 'mycloud_owner' THEN
        RAISE EXCEPTION
            'Migration 00010 must run as mycloud_owner (current_user=%)',
            current_user;
    END IF;
END;
$$;
-- +goose StatementEnd

-- INSERT ... RETURNING is subject to the SELECT policy. During the INSERT
-- statement, querying organizations again from a SECURITY DEFINER helper
-- is not a reliable way to prove ownership of the just-created tuple.
-- Compare the row's creator column directly instead. The trigger below makes
-- that identity immutable after insert.
DROP POLICY IF EXISTS organizations_tenant_select ON tenancy.organizations;
CREATE POLICY organizations_tenant_select ON tenancy.organizations
    FOR SELECT TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR id = app_private.current_organization_id())
        AND (
            created_by_user_id = app_private.current_user_id()
            OR app_private.is_active_organization_member(id)
            OR app_private.has_current_invitation_token_for_organization(id)
        )
    );

-- Do not permit an organization creator to be reassigned by an organization
-- administrator. The creator column is part of the RLS identity boundary.
-- The organization primary key is immutable for the same reason.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.guard_organization_identity_immutable()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog
AS $$
BEGIN
    IF NEW.id IS DISTINCT FROM OLD.id THEN
        RAISE EXCEPTION 'organization id is immutable'
            USING ERRCODE = '42501';
    END IF;

    IF NEW.created_by_user_id IS DISTINCT FROM OLD.created_by_user_id THEN
        RAISE EXCEPTION 'organization creator is immutable'
            USING ERRCODE = '42501';
    END IF;

    RETURN NEW;
END;
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION
    app_private.guard_organization_identity_immutable()
FROM PUBLIC;

DROP TRIGGER IF EXISTS trg_guard_organization_identity_immutable
    ON tenancy.organizations;
CREATE TRIGGER trg_guard_organization_identity_immutable
BEFORE UPDATE OF id, created_by_user_id
ON tenancy.organizations
FOR EACH ROW
EXECUTE FUNCTION app_private.guard_organization_identity_immutable();

-- The role_bindings SELECT policy previously called the BYPASSRLS helper
-- directly as mycloud_app. That helper is intentionally not executable by
-- runtime roles. Use a narrow SECURITY DEFINER wrapper owned by mycloud_owner,
-- following the existing can_read_project/can_create_project pattern.
-- The wrapper performs no table access itself and passes only the fixed
-- projects.read permission to the restricted mycloud_rls helper.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_read_project_role_bindings(
    target_organization_id UUID,
    target_project_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT app_private.has_project_permission(
        target_organization_id,
        target_project_id,
        'projects.read'
    );
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION
    app_private.can_read_project_role_bindings(UUID, UUID)
FROM PUBLIC;
GRANT EXECUTE ON FUNCTION
    app_private.can_read_project_role_bindings(UUID, UUID)
TO mycloud_app;

DROP POLICY IF EXISTS role_bindings_tenant_select ON iam.role_bindings;
CREATE POLICY role_bindings_tenant_select ON iam.role_bindings
    FOR SELECT TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            user_id = app_private.current_user_id()
            OR app_private.can_manage_organization_role_bindings(organization_id)
            OR (
                project_id IS NOT NULL
                AND app_private.can_read_project_role_bindings(
                    organization_id,
                    project_id
                )
            )
        )
    );

-- +goose Down

DROP POLICY IF EXISTS role_bindings_tenant_select ON iam.role_bindings;
CREATE POLICY role_bindings_tenant_select ON iam.role_bindings
    FOR SELECT TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            user_id = app_private.current_user_id()
            OR app_private.can_manage_organization_role_bindings(organization_id)
            OR (
                project_id IS NOT NULL
                AND app_private.has_project_permission(
                    organization_id,
                    project_id,
                    'projects.read'
                )
            )
        )
    );

REVOKE ALL ON FUNCTION
    app_private.can_read_project_role_bindings(UUID, UUID)
FROM PUBLIC, mycloud_app;
DROP FUNCTION IF EXISTS
    app_private.can_read_project_role_bindings(UUID, UUID);

DROP TRIGGER IF EXISTS trg_guard_organization_identity_immutable
    ON tenancy.organizations;
DROP FUNCTION IF EXISTS
    app_private.guard_organization_identity_immutable();

DROP POLICY IF EXISTS organizations_tenant_select ON tenancy.organizations;
CREATE POLICY organizations_tenant_select ON tenancy.organizations
    FOR SELECT TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR id = app_private.current_organization_id())
        AND (
            app_private.is_active_organization_member(id)
            OR app_private.is_organization_creator(id)
            OR app_private.has_current_invitation_token_for_organization(id)
        )
    );
