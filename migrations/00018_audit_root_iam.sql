-- +goose Up

-- General audit records include events that do not have a user target, such as
-- organization creation, invitation lifecycle, and resource lifecycle events.
ALTER TABLE audit.events ALTER COLUMN target_user_id DROP NOT NULL;

ALTER TABLE audit.events DROP CONSTRAINT IF EXISTS events_action_check;
ALTER TABLE audit.events ADD CONSTRAINT events_action_check CHECK (action IN (
    'organization.created',
    'organization.member.role_changed',
    'organization.member.suspended',
    'organization.member.reactivated',
    'organization.member.removed',
    'organization.invitation.created',
    'organization.invitation.resent',
    'organization.invitation.revoked',
    'organization.invitation.accepted',
    'project.member.added',
    'project.member.role_changed',
    'project.member.suspended',
    'project.member.reactivated',
    'project.member.removed'
));

-- Do not replace app_private.can_invite_organization_role here. That helper is
-- intentionally owned by mycloud_rls after scripts/transfer-db-ownership.sql
-- runs, and the migration role is deliberately unable to SET ROLE mycloud_rls.
-- Add a separate, narrowly-scoped policy predicate owned by mycloud_owner.

-- The account creator's owner binding remains the non-transferable root
-- identity. Security auditors receive read-only access to audit history.
INSERT INTO iam.permissions (scope_type, permission_key, description)
VALUES ('organization', 'audit.events.read', 'Read organization and project audit history')
ON CONFLICT DO NOTHING;

INSERT INTO iam.roles (scope_type, role_key, display_name, is_system)
VALUES ('organization', 'security_auditor', 'Security Auditor', TRUE)
ON CONFLICT (scope_type, role_key) DO NOTHING;

-- The existing invitation predicate remains a low-level BYPASSRLS helper. This
-- companion predicate is owned by mycloud_owner and can safely inspect the
-- non-RLS role catalogue while delegating the owner check to the existing
-- SECURITY DEFINER permission helper. Only security_auditor is accepted here.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_invite_security_auditor(
    target_organization_id UUID,
    target_role_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT EXISTS (
        SELECT 1
          FROM iam.roles r
         WHERE r.id = target_role_id
           AND r.scope_type = 'organization'
           AND r.role_key = 'security_auditor'
           AND app_private.has_organization_permission(
               target_organization_id, 'organizations.delete'
           )
    );
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION app_private.can_invite_security_auditor(UUID, UUID)
    FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_private.can_invite_security_auditor(UUID, UUID)
    TO mycloud_app;

-- Extend invitation authorization without changing ownership of the original
-- BYPASSRLS predicate. The owner permission check is evaluated inside the
-- narrowly-scoped companion predicate above.
DROP POLICY IF EXISTS invitations_tenant_insert ON tenancy.invitations;
CREATE POLICY invitations_tenant_insert ON tenancy.invitations
    FOR INSERT TO mycloud_app
    WITH CHECK (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND invited_by_user_id = app_private.current_user_id()
        AND app_private.can_manage_organization(organization_id)
        AND (
            app_private.can_invite_organization_role(organization_id, role_id)
            OR app_private.can_invite_security_auditor(organization_id, role_id)
        )
    );

INSERT INTO iam.role_permissions (scope_type, role_id, permission_key)
SELECT 'organization', r.id, 'audit.events.read'
FROM iam.roles r
WHERE r.scope_type = 'organization'
  AND r.role_key IN ('owner', 'admin', 'security_auditor')
ON CONFLICT DO NOTHING;

INSERT INTO iam.role_permissions (scope_type, role_id, permission_key)
SELECT 'organization', r.id, p.permission_key
FROM iam.roles r
JOIN iam.permissions p ON p.scope_type = 'organization'
WHERE r.scope_type = 'organization'
  AND r.role_key = 'security_auditor'
  AND p.permission_key IN ('organizations.read', 'projects.read')
ON CONFLICT DO NOTHING;

-- Auditors can see both IAM audit entries and the existing immutable resource
-- lifecycle stream. Other callers retain their previous visibility rules.
DROP POLICY IF EXISTS audit_events_tenant_select ON audit.events;
CREATE POLICY audit_events_tenant_select ON audit.events
    FOR SELECT TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            app_private.can_manage_organization(organization_id)
            OR app_private.has_organization_permission(organization_id, 'audit.events.read')
            OR actor_user_id = app_private.current_user_id()
            OR target_user_id = app_private.current_user_id()
        )
    );

DROP POLICY IF EXISTS inventory_lifecycle_select ON inventory.lifecycle_events;
CREATE POLICY inventory_lifecycle_select ON inventory.lifecycle_events
    FOR SELECT TO mycloud_app
    USING (
        app_private.can_read_inventory_resource(organization_id, project_id)
        OR app_private.has_organization_permission(organization_id, 'audit.events.read')
    );

-- Preserve existing organization-manager and project-member-manager writes.
-- A verified invitee may append only their own invitation-accepted event while
-- the same token-backed invitation is still pending; the application appends
-- this event immediately before consuming the invitation in the same txn.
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
            OR (
                action = 'organization.invitation.accepted'
                AND target_user_id = app_private.current_user_id()
                AND app_private.can_accept_invitation(organization_id, target_user_id)
            )
        )
    );

COMMENT ON TABLE audit.events IS
'Append-only organization audit stream. Nullable target_user_id supports account-level and lifecycle events; visibility is permission- and tenant-scoped.';

-- +goose Down

-- Restore the original invitation policy and remove the scoped extension.
DROP POLICY IF EXISTS invitations_tenant_insert ON tenancy.invitations;
CREATE POLICY invitations_tenant_insert ON tenancy.invitations
    FOR INSERT TO mycloud_app
    WITH CHECK (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND invited_by_user_id = app_private.current_user_id()
        AND app_private.can_manage_organization(organization_id)
        AND app_private.can_invite_organization_role(organization_id, role_id)
    );

REVOKE ALL ON FUNCTION app_private.can_invite_security_auditor(UUID, UUID)
    FROM PUBLIC, mycloud_app;
DROP FUNCTION IF EXISTS app_private.can_invite_security_auditor(UUID, UUID);

-- Keep the expanded action constraint and nullable target column on rollback:
-- new immutable events may already depend on both, so narrowing either would
-- destroy or reject valid audit history. Revert only the permission grants.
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
                    app_private.can_manage_project_members(organization_id, (metadata->>'project_id')::uuid)
                    OR app_private.can_manage_project_role_bindings(organization_id, (metadata->>'project_id')::uuid)
                )
            )
        )
    );

DROP POLICY IF EXISTS audit_events_tenant_select ON audit.events;
CREATE POLICY audit_events_tenant_select ON audit.events
    FOR SELECT TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            app_private.can_manage_organization(organization_id)
            OR actor_user_id = app_private.current_user_id()
            OR target_user_id = app_private.current_user_id()
        )
    );

DROP POLICY IF EXISTS inventory_lifecycle_select ON inventory.lifecycle_events;
CREATE POLICY inventory_lifecycle_select ON inventory.lifecycle_events
    FOR SELECT TO mycloud_app
    USING (app_private.can_read_inventory_resource(organization_id, project_id));

DELETE FROM iam.role_permissions
WHERE scope_type = 'organization'
  AND permission_key = 'audit.events.read'
  AND role_id IN (
      SELECT id FROM iam.roles
      WHERE scope_type = 'organization' AND role_key = 'security_auditor'
  );
DELETE FROM iam.role_permissions
WHERE scope_type = 'organization' AND permission_key IN ('organizations.read', 'projects.read')
  AND role_id IN (
      SELECT id FROM iam.roles
      WHERE scope_type = 'organization' AND role_key = 'security_auditor'
  );
DELETE FROM iam.roles WHERE scope_type = 'organization' AND role_key = 'security_auditor';
DELETE FROM iam.permissions WHERE scope_type = 'organization' AND permission_key = 'audit.events.read';
