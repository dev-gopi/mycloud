-- +goose Up

-- Runtime RLS policies must not call the low-level BYPASSRLS authorization
-- helpers directly. Those helpers are deliberately executable only by the
-- non-login owner role and the reviewed helper role. These fixed-purpose
-- SECURITY DEFINER wrappers preserve that boundary for the API role.
-- +goose StatementBegin
DO $$
BEGIN
    IF current_user <> 'mycloud_owner' THEN
        RAISE EXCEPTION
            'Migration 00021 must run as mycloud_owner (current_user=%)', current_user;
    END IF;
END;
$$;
-- +goose StatementEnd

-- Audit visibility is a single fixed permission. The organization scope is
-- still checked by the calling RLS policy and by has_organization_permission.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_read_audit_events(
    target_organization_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT app_private.has_organization_permission(
        target_organization_id,
        'audit.events.read'
    );
$$;
-- +goose StatementEnd

-- IAM policy read and write checks use separate fixed permissions. There is
-- intentionally no generic wrapper accepting an arbitrary permission string.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_read_iam_policies(
    target_organization_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT app_private.has_organization_permission(
        target_organization_id,
        'iam.policies.read'
    );
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_manage_iam_policies(
    target_organization_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT app_private.has_organization_permission(
        target_organization_id,
        'iam.policies.manage'
    );
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION app_private.can_read_audit_events(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_read_iam_policies(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_manage_iam_policies(UUID) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_private.can_read_audit_events(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_read_iam_policies(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_manage_iam_policies(UUID) TO mycloud_app;

-- Replace the audit read policies created by the earlier audit migration.
DROP POLICY IF EXISTS audit_events_tenant_select ON audit.events;
CREATE POLICY audit_events_tenant_select ON audit.events
    FOR SELECT TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            app_private.can_manage_organization(organization_id)
            OR app_private.can_read_audit_events(organization_id)
            OR actor_user_id = app_private.current_user_id()
            OR target_user_id = app_private.current_user_id()
        )
    );

DROP POLICY IF EXISTS inventory_lifecycle_select ON inventory.lifecycle_events;
CREATE POLICY inventory_lifecycle_select ON inventory.lifecycle_events
    FOR SELECT TO mycloud_app
    USING (
        app_private.can_read_inventory_resource(organization_id, project_id)
        OR app_private.can_read_audit_events(organization_id)
    );

-- Rebuild custom policy table policies using narrow wrappers. The API role
-- never receives EXECUTE on has_organization_permission itself.
DROP POLICY IF EXISTS iam_policies_tenant_select ON iam.policies;
CREATE POLICY iam_policies_tenant_select ON iam.policies
    FOR SELECT TO mycloud_app
    USING (
        organization_id = app_private.current_organization_id()
        AND app_private.can_read_iam_policies(organization_id)
    );

DROP POLICY IF EXISTS iam_policies_tenant_insert ON iam.policies;
CREATE POLICY iam_policies_tenant_insert ON iam.policies
    FOR INSERT TO mycloud_app
    WITH CHECK (
        organization_id = app_private.current_organization_id()
        AND created_by_user_id = app_private.current_user_id()
        AND updated_by_user_id = app_private.current_user_id()
        AND app_private.can_manage_iam_policies(organization_id)
    );

DROP POLICY IF EXISTS iam_policies_tenant_update ON iam.policies;
CREATE POLICY iam_policies_tenant_update ON iam.policies
    FOR UPDATE TO mycloud_app
    USING (
        organization_id = app_private.current_organization_id()
        AND app_private.can_manage_iam_policies(organization_id)
    )
    WITH CHECK (
        organization_id = app_private.current_organization_id()
        AND updated_by_user_id = app_private.current_user_id()
        AND app_private.can_manage_iam_policies(organization_id)
    );

DROP POLICY IF EXISTS iam_policies_tenant_delete ON iam.policies;
CREATE POLICY iam_policies_tenant_delete ON iam.policies
    FOR DELETE TO mycloud_app
    USING (
        organization_id = app_private.current_organization_id()
        AND app_private.can_manage_iam_policies(organization_id)
    );

DROP POLICY IF EXISTS iam_policy_bindings_tenant_select ON iam.policy_bindings;
CREATE POLICY iam_policy_bindings_tenant_select ON iam.policy_bindings
    FOR SELECT TO mycloud_app
    USING (
        organization_id = app_private.current_organization_id()
        AND app_private.can_read_iam_policies(organization_id)
    );

DROP POLICY IF EXISTS iam_policy_bindings_tenant_insert ON iam.policy_bindings;
CREATE POLICY iam_policy_bindings_tenant_insert ON iam.policy_bindings
    FOR INSERT TO mycloud_app
    WITH CHECK (
        organization_id = app_private.current_organization_id()
        AND created_by_user_id = app_private.current_user_id()
        AND app_private.can_manage_iam_policies(organization_id)
        AND (
            principal_role_id IS NOT NULL
            OR EXISTS (
                SELECT 1
                  FROM iam.policies policy_target
                 WHERE policy_target.organization_id = policy_bindings.organization_id
                   AND policy_target.id = policy_bindings.policy_id
                   AND app_private.is_active_policy_user_target(
                       policy_bindings.organization_id,
                       policy_target.project_id,
                       policy_bindings.principal_user_id
                   )
            )
        )
    );

DROP POLICY IF EXISTS iam_policy_bindings_tenant_delete ON iam.policy_bindings;
CREATE POLICY iam_policy_bindings_tenant_delete ON iam.policy_bindings
    FOR DELETE TO mycloud_app
    USING (
        organization_id = app_private.current_organization_id()
        AND app_private.can_manage_iam_policies(organization_id)
    );

-- Policy lifecycle audit inserts use the same fixed-purpose wrapper. This is
-- the path that previously attempted to execute has_organization_permission
-- directly as mycloud_app, including during organization-created events.
DROP POLICY IF EXISTS audit_events_tenant_insert ON audit.events;
CREATE POLICY audit_events_tenant_insert ON audit.events
    FOR INSERT TO mycloud_app
    WITH CHECK (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND actor_user_id = app_private.current_user_id()
        AND (
            app_private.can_manage_organization(organization_id)
            OR (
                action LIKE 'project.member.%'
                AND COALESCE(metadata->>'project_id', '') ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
                AND (
                    app_private.can_manage_project_members(
                        organization_id,
                        (metadata->>'project_id')::uuid
                    )
                    OR app_private.can_manage_project_role_bindings(
                        organization_id,
                        (metadata->>'project_id')::uuid
                    )
                )
            )
            OR (
                action = 'organization.invitation.accepted'
                AND target_user_id = app_private.current_user_id()
                AND app_private.can_accept_invitation(organization_id, target_user_id)
            )
            OR (
                action LIKE 'iam.policy.%'
                AND app_private.can_manage_iam_policies(organization_id)
            )
        )
    );

COMMENT ON FUNCTION app_private.can_read_audit_events(UUID) IS
'Narrow SECURITY DEFINER wrapper for audit.events.read; owned by mycloud_owner and callable by mycloud_app.';
COMMENT ON FUNCTION app_private.can_read_iam_policies(UUID) IS
'Narrow SECURITY DEFINER wrapper for iam.policies.read; owned by mycloud_owner and callable by mycloud_app.';
COMMENT ON FUNCTION app_private.can_manage_iam_policies(UUID) IS
'Narrow SECURITY DEFINER wrapper for iam.policies.manage; owned by mycloud_owner and callable by mycloud_app.';

-- +goose Down
-- This is a forward-only privilege-boundary correction. Reverting to policies
-- that invoke BYPASSRLS helpers as mycloud_app would reintroduce the reported
-- permission failure and weaken the intended role separation.
-- +goose StatementBegin
DO $$
BEGIN
    RAISE EXCEPTION
        'Migration 00021 is forward-only; retain the restricted RLS helper wrappers';
END;
$$;
-- +goose StatementEnd
