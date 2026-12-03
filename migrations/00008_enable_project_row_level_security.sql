-- +goose Up

-- RLS must not be bypassed by the database role used by the application.
-- The local bootstrap creates mycloud_app as a normal, non-superuser role.
-- If this migration runs as a superuser or BYPASSRLS role, stop rather than
-- giving a false impression that policies are protecting application queries.
-- +goose StatementBegin
DO $$
DECLARE
    role_is_superuser BOOLEAN;
    role_bypasses_rls BOOLEAN;
BEGIN
    SELECT rolsuper, rolbypassrls
      INTO role_is_superuser, role_bypasses_rls
      FROM pg_catalog.pg_roles
     WHERE rolname = current_user;

    IF COALESCE(role_is_superuser, TRUE) OR COALESCE(role_bypasses_rls, TRUE) THEN
        RAISE EXCEPTION 'MyCloud RLS migration must run as a non-superuser role without BYPASSRLS (current_user=%)', current_user;
    END IF;
END;
$$;
-- +goose StatementEnd

CREATE SCHEMA IF NOT EXISTS app_private;
REVOKE ALL ON SCHEMA app_private FROM PUBLIC;
GRANT USAGE ON SCHEMA app_private TO mycloud_app;

-- Read the authenticated principal from transaction-local context.
-- A missing or malformed value returns NULL and therefore denies access.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.current_user_id()
RETURNS UUID
LANGUAGE plpgsql
STABLE
SET search_path = pg_catalog
AS $$
DECLARE
    raw_user_id TEXT;
BEGIN
    raw_user_id := NULLIF(current_setting('mycloud.user_id', TRUE), '');
    IF raw_user_id IS NULL THEN
        RETURN NULL;
    END IF;

    BEGIN
        RETURN raw_user_id::UUID;
    EXCEPTION WHEN invalid_text_representation THEN
        RETURN NULL;
    END;
END;
$$;
-- +goose StatementEnd

-- Organization-level permissions are used for organization-wide project
-- operations such as creating or listing projects.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.has_organization_permission(
    target_organization_id UUID,
    required_permission TEXT
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT EXISTS (
        SELECT 1
          FROM identity.users AS u
          JOIN tenancy.organization_memberships AS om
            ON om.user_id = u.id
           AND om.organization_id = target_organization_id
           AND om.status = 'active'
          JOIN tenancy.organizations AS o
            ON o.id = om.organization_id
           AND o.status = 'active'
          JOIN iam.role_bindings AS rb
            ON rb.organization_id = om.organization_id
           AND rb.user_id = om.user_id
           AND rb.scope_type = 'organization'
           AND rb.project_id IS NULL
          JOIN iam.role_permissions AS rp
            ON rp.scope_type = rb.scope_type
           AND rp.role_id = rb.role_id
           AND rp.permission_key = required_permission
         WHERE u.id = app_private.current_user_id()
           AND u.status = 'active'
    );
$$;
-- +goose StatementEnd

-- Project-level permissions require an active organization membership, an
-- active project membership, and an explicit project-scoped role binding.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.has_project_permission(
    target_organization_id UUID,
    target_project_id UUID,
    required_permission TEXT
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT EXISTS (
        SELECT 1
          FROM identity.users AS u
          JOIN tenancy.organization_memberships AS om
            ON om.user_id = u.id
           AND om.organization_id = target_organization_id
           AND om.status = 'active'
          JOIN tenancy.organizations AS o
            ON o.id = om.organization_id
           AND o.status = 'active'
          JOIN tenancy.project_memberships AS pm
            ON pm.organization_id = om.organization_id
           AND pm.user_id = om.user_id
           AND pm.project_id = target_project_id
           AND pm.status = 'active'
          JOIN iam.role_bindings AS rb
            ON rb.organization_id = pm.organization_id
           AND rb.user_id = pm.user_id
           AND rb.project_id = pm.project_id
           AND rb.scope_type = 'project'
          JOIN iam.role_permissions AS rp
            ON rp.scope_type = rb.scope_type
           AND rp.role_id = rb.role_id
           AND rp.permission_key = required_permission
         WHERE u.id = app_private.current_user_id()
           AND u.status = 'active'
    );
$$;
-- +goose StatementEnd

-- Project SELECT is allowed to users with organization-level projects.read
-- (the existing organization list permission) or an explicit project-level
-- projects.read binding. Individual project API routes still pass through IAM.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_read_project(
    target_organization_id UUID,
    target_project_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT app_private.has_organization_permission(target_organization_id, 'projects.read')
        OR app_private.has_project_permission(target_organization_id, target_project_id, 'projects.read');
$$;
-- +goose StatementEnd

-- Project creation is governed by the existing organization-scoped permission.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_create_project(target_organization_id UUID)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT app_private.has_organization_permission(target_organization_id, 'projects.create');
$$;
-- +goose StatementEnd

-- Updates and deletes require the matching project permission or the
-- corresponding organization-wide project permission.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_update_project(
    target_organization_id UUID,
    target_project_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT app_private.has_organization_permission(target_organization_id, 'projects.update')
        OR app_private.has_project_permission(target_organization_id, target_project_id, 'projects.update');
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_delete_project(
    target_organization_id UUID,
    target_project_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT app_private.has_organization_permission(target_organization_id, 'projects.delete')
        OR app_private.has_project_permission(target_organization_id, target_project_id, 'projects.delete');
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION app_private.current_user_id() FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.has_organization_permission(UUID, TEXT) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.has_project_permission(UUID, UUID, TEXT) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_read_project(UUID, UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_create_project(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_update_project(UUID, UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_delete_project(UUID, UUID) FROM PUBLIC;

GRANT EXECUTE ON FUNCTION app_private.current_user_id() TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.has_organization_permission(UUID, TEXT) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.has_project_permission(UUID, UUID, TEXT) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_read_project(UUID, UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_create_project(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_update_project(UUID, UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_delete_project(UUID, UUID) TO mycloud_app;

ALTER TABLE tenancy.projects ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenancy.projects FORCE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS projects_tenant_select ON tenancy.projects;
CREATE POLICY projects_tenant_select
    ON tenancy.projects
    FOR SELECT
    USING (app_private.can_read_project(organization_id, id));

DROP POLICY IF EXISTS projects_tenant_insert ON tenancy.projects;
CREATE POLICY projects_tenant_insert
    ON tenancy.projects
    FOR INSERT
    WITH CHECK (created_by_user_id = app_private.current_user_id()
        AND app_private.can_create_project(organization_id));

DROP POLICY IF EXISTS projects_tenant_update ON tenancy.projects;
CREATE POLICY projects_tenant_update
    ON tenancy.projects
    FOR UPDATE
    USING (app_private.can_update_project(organization_id, id))
    WITH CHECK (app_private.can_update_project(organization_id, id));

DROP POLICY IF EXISTS projects_tenant_delete ON tenancy.projects;
CREATE POLICY projects_tenant_delete
    ON tenancy.projects
    FOR DELETE
    USING (app_private.can_delete_project(organization_id, id));

COMMENT ON TABLE tenancy.projects IS
'RLS is forced. Application queries must set mycloud.user_id transaction-locally using internal/platform/dbscope.';

-- +goose Down
DROP POLICY IF EXISTS projects_tenant_delete ON tenancy.projects;
DROP POLICY IF EXISTS projects_tenant_update ON tenancy.projects;
DROP POLICY IF EXISTS projects_tenant_insert ON tenancy.projects;
DROP POLICY IF EXISTS projects_tenant_select ON tenancy.projects;

ALTER TABLE tenancy.projects NO FORCE ROW LEVEL SECURITY;
ALTER TABLE tenancy.projects DISABLE ROW LEVEL SECURITY;

DROP FUNCTION IF EXISTS app_private.can_delete_project(UUID, UUID);
DROP FUNCTION IF EXISTS app_private.can_update_project(UUID, UUID);
DROP FUNCTION IF EXISTS app_private.can_create_project(UUID);
DROP FUNCTION IF EXISTS app_private.can_read_project(UUID, UUID);
DROP FUNCTION IF EXISTS app_private.has_project_permission(UUID, UUID, TEXT);
DROP FUNCTION IF EXISTS app_private.has_organization_permission(UUID, TEXT);
DROP FUNCTION IF EXISTS app_private.current_user_id();
DROP SCHEMA IF EXISTS app_private;
