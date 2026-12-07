-- +goose Up

-- Keep the current project-join timestamp separate from the immutable row
-- creation timestamp so a removed member who rejoins receives a new joined_at.
ALTER TABLE tenancy.project_memberships
    ADD COLUMN joined_at TIMESTAMPTZ;
UPDATE tenancy.project_memberships SET joined_at = created_at WHERE joined_at IS NULL;
ALTER TABLE tenancy.project_memberships
    ALTER COLUMN joined_at SET DEFAULT NOW(),
    ALTER COLUMN joined_at SET NOT NULL;

-- Project administrators may add only users whose organization membership is
-- active. This SECURITY DEFINER lookup is narrowly scoped to one organization,
-- project and target user so project managers do not gain broad visibility into
-- organization membership records protected by RLS.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.is_active_organization_member_for_project(
    target_organization_id UUID,
    target_project_id UUID,
    target_user_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT EXISTS (
        SELECT 1
          FROM identity.users u
          JOIN tenancy.organization_memberships om
            ON om.user_id = u.id
          JOIN tenancy.organizations o
            ON o.id = om.organization_id
          JOIN tenancy.projects p
            ON p.organization_id = om.organization_id
         WHERE u.id = target_user_id
           AND u.status = 'active'
           -- Restrict this callable predicate to the transaction's tenant.
           -- Invalid or absent context fails closed without an unsafe UUID cast.
           AND target_organization_id = CASE
               WHEN NULLIF(current_setting('mycloud.organization_id', TRUE), '')
                    ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
               THEN NULLIF(current_setting('mycloud.organization_id', TRUE), '')::uuid
               ELSE NULL::uuid
           END
           AND om.organization_id = target_organization_id
           AND om.status = 'active'
           AND o.status = 'active'
           AND p.id = target_project_id
           AND p.status = 'active'
    );
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION app_private.is_active_organization_member_for_project(UUID, UUID, UUID) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_private.is_active_organization_member_for_project(UUID, UUID, UUID) TO mycloud_app;

-- Enforce the active-parent-membership rule at the database boundary as well
-- as in the application service. Keep the project creator bootstrap path.
DROP POLICY IF EXISTS project_memberships_tenant_insert ON tenancy.project_memberships;
CREATE POLICY project_memberships_tenant_insert ON tenancy.project_memberships
    FOR INSERT TO mycloud_app
    WITH CHECK (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND app_private.is_active_organization_member_for_project(
            organization_id, project_id, user_id
        )
        AND (
            app_private.can_manage_project_members(organization_id, project_id)
            OR (
                app_private.is_project_creator(organization_id, project_id)
                AND user_id = app_private.current_user_id()
                AND status = 'active'
            )
        )
    );

-- A project membership may be made active only while its parent organization
-- membership is active. Suspended/removed rows can still be cleaned up by an
-- authorized manager even when the parent membership is no longer active.
DROP POLICY IF EXISTS project_memberships_tenant_update ON tenancy.project_memberships;
CREATE POLICY project_memberships_tenant_update ON tenancy.project_memberships
    FOR UPDATE TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            app_private.can_manage_project_members(organization_id, project_id)
            OR app_private.can_accept_invitation(organization_id, user_id)
        )
    )
    WITH CHECK (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            app_private.can_manage_project_members(organization_id, project_id)
            OR (app_private.can_accept_invitation(organization_id, user_id) AND status = 'removed')
        )
        AND (
            status <> 'active'
            OR app_private.is_active_organization_member_for_project(
                organization_id, project_id, user_id
            )
        )
    );

-- The original audit stream was organization-manager-only. Permit project
-- member managers to append project membership events when metadata contains a
-- valid project UUID and the actor has project membership-management permission.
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
                        organization_id, (metadata->>'project_id')::uuid
                    )
                    OR app_private.can_manage_project_role_bindings(
                        organization_id, (metadata->>'project_id')::uuid
                    )
                )
            )
        )
    );

-- Extend the append-only audit action catalog without changing historical rows.
ALTER TABLE audit.events DROP CONSTRAINT IF EXISTS events_action_check;
ALTER TABLE audit.events ADD CONSTRAINT events_action_check CHECK (action IN (
    'organization.member.role_changed',
    'organization.member.suspended',
    'organization.member.reactivated',
    'organization.member.removed',
    'project.member.added',
    'project.member.role_changed',
    'project.member.suspended',
    'project.member.reactivated',
    'project.member.removed'
));

-- +goose Down

ALTER TABLE audit.events DROP CONSTRAINT IF EXISTS events_action_check;
ALTER TABLE audit.events ADD CONSTRAINT events_action_check CHECK (action IN (
    'organization.member.role_changed',
    'organization.member.suspended',
    'organization.member.reactivated',
    'organization.member.removed'
));

DROP POLICY IF EXISTS audit_events_tenant_insert ON audit.events;
CREATE POLICY audit_events_tenant_insert ON audit.events
    FOR INSERT TO mycloud_app
    WITH CHECK (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND actor_user_id = app_private.current_user_id()
        AND app_private.can_manage_organization(organization_id)
    );

DROP POLICY IF EXISTS project_memberships_tenant_insert ON tenancy.project_memberships;
CREATE POLICY project_memberships_tenant_insert ON tenancy.project_memberships
    FOR INSERT TO mycloud_app
    WITH CHECK (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            app_private.can_manage_project_members(organization_id, project_id)
            OR (
                app_private.is_project_creator(organization_id, project_id)
                AND user_id = app_private.current_user_id()
                AND status = 'active'
            )
        )
    );

DROP POLICY IF EXISTS project_memberships_tenant_update ON tenancy.project_memberships;
CREATE POLICY project_memberships_tenant_update ON tenancy.project_memberships
    FOR UPDATE TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            app_private.can_manage_project_members(organization_id, project_id)
            OR app_private.can_accept_invitation(organization_id, user_id)
        )
    )
    WITH CHECK (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            app_private.can_manage_project_members(organization_id, project_id)
            OR (app_private.can_accept_invitation(organization_id, user_id) AND status = 'removed')
        )
    );

REVOKE ALL ON FUNCTION app_private.is_active_organization_member_for_project(UUID, UUID, UUID) FROM PUBLIC, mycloud_app;
DROP FUNCTION IF EXISTS app_private.is_active_organization_member_for_project(UUID, UUID, UUID);
ALTER TABLE tenancy.project_memberships DROP COLUMN IF EXISTS joined_at;
