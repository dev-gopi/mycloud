-- +goose Up

-- Tenant-scoped custom IAM policies. Policy actions are exact
-- permission-catalog keys (no action wildcards). Resource patterns are scoped
-- to the owning organization/project and may use a trailing '*' for resources.
CREATE TABLE iam.policies (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID NOT NULL REFERENCES tenancy.organizations(id) ON DELETE CASCADE,
    project_id UUID,
    scope_type TEXT NOT NULL CHECK (scope_type IN ('organization', 'project')),
    name VARCHAR(64) NOT NULL CHECK (name ~ '^[A-Za-z0-9][A-Za-z0-9 _.-]{0,63}$'),
    description VARCHAR(512) NOT NULL DEFAULT '',
    document JSONB NOT NULL,
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_by_user_id UUID NOT NULL,
    updated_by_user_id UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_iam_policy_scope CHECK (
        (scope_type = 'organization' AND project_id IS NULL)
        OR (scope_type = 'project' AND project_id IS NOT NULL)
    ),
    CONSTRAINT ck_iam_policy_document CHECK (
        jsonb_typeof(document) = 'object'
        AND document->>'version' = '2026-12-07'
        AND jsonb_typeof(document->'statements') = 'array'
        AND jsonb_array_length(document->'statements') BETWEEN 1 AND 50
    ),
    CONSTRAINT uq_iam_policy_scope_identity UNIQUE (organization_id, id, scope_type),
    CONSTRAINT fk_iam_policy_project FOREIGN KEY (organization_id, project_id)
        REFERENCES tenancy.projects(organization_id, id) ON DELETE CASCADE,
    CONSTRAINT fk_iam_policy_creator FOREIGN KEY (organization_id, created_by_user_id)
        REFERENCES tenancy.organization_memberships(organization_id, user_id) ON DELETE RESTRICT,
    CONSTRAINT fk_iam_policy_updater FOREIGN KEY (organization_id, updated_by_user_id)
        REFERENCES tenancy.organization_memberships(organization_id, user_id) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX uq_iam_policy_org_name
    ON iam.policies(organization_id, lower(name));
CREATE INDEX idx_iam_policies_project
    ON iam.policies(organization_id, project_id, updated_at DESC);

CREATE TABLE iam.policy_bindings (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID NOT NULL,
    policy_id UUID NOT NULL,
    scope_type TEXT NOT NULL CHECK (scope_type IN ('organization', 'project')),
    principal_user_id UUID,
    principal_role_id UUID,
    created_by_user_id UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT ck_iam_policy_binding_principal CHECK (
        (principal_user_id IS NOT NULL AND principal_role_id IS NULL)
        OR (principal_user_id IS NULL AND principal_role_id IS NOT NULL)
    ),
    CONSTRAINT fk_iam_policy_binding_policy FOREIGN KEY (organization_id, policy_id, scope_type)
        REFERENCES iam.policies(organization_id, id, scope_type) ON DELETE CASCADE,
    CONSTRAINT fk_iam_policy_binding_user FOREIGN KEY (organization_id, principal_user_id)
        REFERENCES tenancy.organization_memberships(organization_id, user_id) ON DELETE CASCADE,
    CONSTRAINT fk_iam_policy_binding_role FOREIGN KEY (principal_role_id, scope_type)
        REFERENCES iam.roles(id, scope_type) ON DELETE RESTRICT,
    CONSTRAINT fk_iam_policy_binding_actor FOREIGN KEY (organization_id, created_by_user_id)
        REFERENCES tenancy.organization_memberships(organization_id, user_id) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX uq_iam_policy_binding_user
    ON iam.policy_bindings(policy_id, principal_user_id)
    WHERE principal_user_id IS NOT NULL;
CREATE UNIQUE INDEX uq_iam_policy_binding_role
    ON iam.policy_bindings(policy_id, principal_role_id)
    WHERE principal_role_id IS NOT NULL;
CREATE INDEX idx_iam_policy_bindings_org
    ON iam.policy_bindings(organization_id, policy_id);
CREATE INDEX idx_iam_policy_bindings_user
    ON iam.policy_bindings(organization_id, principal_user_id)
    WHERE principal_user_id IS NOT NULL;
CREATE INDEX idx_iam_policy_bindings_role
    ON iam.policy_bindings(organization_id, principal_role_id)
    WHERE principal_role_id IS NOT NULL;

ALTER TABLE iam.policies ENABLE ROW LEVEL SECURITY;
ALTER TABLE iam.policies FORCE ROW LEVEL SECURITY;
CREATE POLICY iam_policies_owner_maintenance ON iam.policies
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
CREATE POLICY iam_policies_tenant_select ON iam.policies
    FOR SELECT TO mycloud_app
    USING (
        organization_id = app_private.current_organization_id()
        AND app_private.has_organization_permission(organization_id, 'iam.policies.read')
    );
CREATE POLICY iam_policies_tenant_insert ON iam.policies
    FOR INSERT TO mycloud_app
    WITH CHECK (
        organization_id = app_private.current_organization_id()
        AND created_by_user_id = app_private.current_user_id()
        AND updated_by_user_id = app_private.current_user_id()
        AND app_private.has_organization_permission(organization_id, 'iam.policies.manage')
    );
CREATE POLICY iam_policies_tenant_update ON iam.policies
    FOR UPDATE TO mycloud_app
    USING (
        organization_id = app_private.current_organization_id()
        AND app_private.has_organization_permission(organization_id, 'iam.policies.manage')
    )
    WITH CHECK (
        organization_id = app_private.current_organization_id()
        AND updated_by_user_id = app_private.current_user_id()
        AND app_private.has_organization_permission(organization_id, 'iam.policies.manage')
    );
CREATE POLICY iam_policies_tenant_delete ON iam.policies
    FOR DELETE TO mycloud_app
    USING (
        organization_id = app_private.current_organization_id()
        AND app_private.has_organization_permission(organization_id, 'iam.policies.manage')
    );

ALTER TABLE iam.policy_bindings ENABLE ROW LEVEL SECURITY;
ALTER TABLE iam.policy_bindings FORCE ROW LEVEL SECURITY;
CREATE POLICY iam_policy_bindings_owner_maintenance ON iam.policy_bindings
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
CREATE POLICY iam_policy_bindings_tenant_select ON iam.policy_bindings
    FOR SELECT TO mycloud_app
    USING (
        organization_id = app_private.current_organization_id()
        AND app_private.has_organization_permission(organization_id, 'iam.policies.read')
    );
CREATE POLICY iam_policy_bindings_tenant_insert ON iam.policy_bindings
    FOR INSERT TO mycloud_app
    WITH CHECK (
        organization_id = app_private.current_organization_id()
        AND created_by_user_id = app_private.current_user_id()
        AND app_private.has_organization_permission(organization_id, 'iam.policies.manage')
    );
CREATE POLICY iam_policy_bindings_tenant_delete ON iam.policy_bindings
    FOR DELETE TO mycloud_app
    USING (
        organization_id = app_private.current_organization_id()
        AND app_private.has_organization_permission(organization_id, 'iam.policies.manage')
    );

-- IAM administration stays RBAC-controlled; custom documents may not delegate
-- or deny these reserved control-plane permissions.
INSERT INTO iam.permissions(scope_type, permission_key, description)
VALUES
    ('organization', 'iam.policies.read', 'Read custom IAM policies and attachments'),
    ('organization', 'iam.policies.manage', 'Create, update, delete and attach custom IAM policies')
ON CONFLICT DO NOTHING;

INSERT INTO iam.role_permissions(scope_type, role_id, permission_key)
SELECT 'organization', r.id, p.permission_key
FROM iam.roles r
JOIN iam.permissions p ON p.scope_type = 'organization'
WHERE r.scope_type = 'organization'
  AND r.role_key IN ('owner', 'admin')
  AND p.permission_key IN ('iam.policies.read', 'iam.policies.manage')
ON CONFLICT DO NOTHING;

INSERT INTO iam.role_permissions(scope_type, role_id, permission_key)
SELECT 'organization', r.id, 'iam.policies.read'
FROM iam.roles r
WHERE r.scope_type = 'organization'
  AND r.role_key = 'security_auditor'
ON CONFLICT DO NOTHING;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.is_active_policy_user_target(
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
    SELECT target_organization_id = NULLIF(current_setting('mycloud.organization_id', TRUE), '')::uuid
       AND EXISTS (
            SELECT 1
              FROM identity.users u
              JOIN tenancy.organization_memberships om
                ON om.organization_id = target_organization_id
               AND om.user_id = target_user_id
               AND om.status = 'active'
              JOIN tenancy.organizations o
                ON o.id = target_organization_id AND o.status = 'active'
             WHERE u.id = target_user_id
               AND u.status = 'active'
               AND (
                    target_project_id IS NULL
                    OR EXISTS (
                        SELECT 1
                          FROM tenancy.project_memberships pm
                          JOIN tenancy.projects p
                            ON p.organization_id = pm.organization_id
                           AND p.id = pm.project_id
                         WHERE pm.organization_id = target_organization_id
                           AND pm.project_id = target_project_id
                           AND pm.user_id = target_user_id
                           AND pm.status = 'active'
                           AND p.status = 'active'
                    )
               )
       );
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION app_private.is_active_policy_user_target(UUID, UUID, UUID) FROM PUBLIC;

-- Policy evaluation executes with a narrowly scoped BYPASSRLS helper role.
-- It returns only the decision bits; policy documents are not exposed through
-- the authorization function to normal application queries.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.evaluate_iam_policies(
    target_user_id UUID,
    target_organization_id UUID,
    target_project_id UUID,
    target_action TEXT,
    target_resource_arn TEXT
)
RETURNS TABLE(policy_allows BOOLEAN, policy_denies BOOLEAN)
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT
        COALESCE(bool_or(policy_statement.value->>'effect' = 'Allow'), FALSE),
        COALESCE(bool_or(policy_statement.value->>'effect' = 'Deny'), FALSE)
      FROM iam.policy_bindings pb
      JOIN iam.policies pol
        ON pol.organization_id = pb.organization_id
       AND pol.id = pb.policy_id
       AND pol.scope_type = pb.scope_type
      JOIN tenancy.organization_memberships om
        ON om.organization_id = pb.organization_id
       AND om.user_id = target_user_id
       AND om.status = 'active'
      JOIN tenancy.organizations o
        ON o.id = pb.organization_id AND o.status = 'active'
      JOIN identity.users u
        ON u.id = target_user_id AND u.status = 'active'
      LEFT JOIN tenancy.project_memberships pm
        ON pm.organization_id = pol.organization_id
       AND pm.project_id = pol.project_id
       AND pm.user_id = target_user_id
       AND pm.status = 'active'
      LEFT JOIN tenancy.projects pr
        ON pr.organization_id = pol.organization_id
       AND pr.id = pol.project_id
       AND pr.status = 'active'
      CROSS JOIN LATERAL jsonb_array_elements(pol.document->'statements') AS policy_statement(value)
     WHERE pb.organization_id = COALESCE(
            target_organization_id,
            (SELECT project_org.organization_id
               FROM tenancy.projects project_org
              WHERE project_org.id = target_project_id)
       )
       AND target_user_id = NULLIF(current_setting('mycloud.user_id', TRUE), '')::uuid
       AND (
            NULLIF(current_setting('mycloud.organization_id', TRUE), '') IS NULL
            OR pb.organization_id = NULLIF(current_setting('mycloud.organization_id', TRUE), '')::uuid
       )
       -- The protected account root identity is the break-glass principal.
       -- Identity policies must not be able to lock the root user out; platform
       -- organization/service controls remain independently enforced.
       AND NOT EXISTS (
            SELECT 1
              FROM iam.role_bindings root_binding
              JOIN iam.roles root_role
                ON root_role.id = root_binding.role_id
               AND root_role.scope_type = 'organization'
               AND root_role.role_key = 'owner'
              JOIN tenancy.organization_memberships root_membership
                ON root_membership.organization_id = root_binding.organization_id
               AND root_membership.user_id = target_user_id
               AND root_membership.status = 'active'
             WHERE root_binding.organization_id = pb.organization_id
               AND root_binding.user_id = target_user_id
               AND root_binding.scope_type = 'organization'
               AND root_binding.project_id IS NULL
       )
       AND (pol.project_id IS NULL OR pol.project_id = target_project_id)
       AND (
            target_project_id IS NULL
            OR EXISTS (
                SELECT 1
                  FROM tenancy.project_memberships active_pm
                  JOIN tenancy.projects active_pr
                    ON active_pr.organization_id = active_pm.organization_id
                   AND active_pr.id = active_pm.project_id
                 WHERE active_pm.organization_id = pb.organization_id
                   AND active_pm.project_id = target_project_id
                   AND active_pm.user_id = target_user_id
                   AND active_pm.status = 'active'
                   AND active_pr.status = 'active'
            )
       )
       AND (pol.project_id IS NULL OR (pm.user_id IS NOT NULL AND pr.id IS NOT NULL))
       AND (
            pb.principal_user_id = target_user_id
            OR EXISTS (
                SELECT 1
                  FROM iam.role_bindings rb
                 WHERE rb.organization_id = pb.organization_id
                   AND rb.user_id = target_user_id
                   AND rb.role_id = pb.principal_role_id
                   AND rb.scope_type = pb.scope_type
                   AND rb.project_id IS NOT DISTINCT FROM pol.project_id
            )
       )
       AND policy_statement.value->'actions' ? target_action
       AND EXISTS (
            SELECT 1
              FROM jsonb_array_elements_text(policy_statement.value->'resources') AS resource_pattern(value)
             WHERE COALESCE(
                       NULLIF(target_resource_arn, ''),
                       'mycloud:organization:' || pb.organization_id::text || ':project:' || target_project_id::text
                   ) = resource_pattern.value
                OR COALESCE(
                       NULLIF(target_resource_arn, ''),
                       'mycloud:organization:' || pb.organization_id::text || ':project:' || target_project_id::text
                   ) LIKE resource_pattern.value || ':%'
                OR COALESCE(
                       NULLIF(target_resource_arn, ''),
                       'mycloud:organization:' || pb.organization_id::text || ':project:' || target_project_id::text
                   ) LIKE replace(resource_pattern.value, '*', '%')
       );
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION app_private.evaluate_iam_policies(UUID, UUID, UUID, TEXT, TEXT)
    FROM PUBLIC;

-- Enforce active same-tenant/project principals in the database itself after
-- the SECURITY DEFINER target-validation helper has been created.
DROP POLICY IF EXISTS iam_policy_bindings_tenant_insert ON iam.policy_bindings;
CREATE POLICY iam_policy_bindings_tenant_insert ON iam.policy_bindings
    FOR INSERT TO mycloud_app
    WITH CHECK (
        organization_id = app_private.current_organization_id()
        AND created_by_user_id = app_private.current_user_id()
        AND app_private.has_organization_permission(organization_id, 'iam.policies.manage')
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

-- Extend the append-only audit catalogue and allow only policy managers to
-- append policy lifecycle events.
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
    'project.member.removed',
    'iam.policy.created',
    'iam.policy.updated',
    'iam.policy.deleted',
    'iam.policy.attached',
    'iam.policy.detached'
));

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
            OR (action = 'organization.invitation.accepted'
                AND target_user_id = app_private.current_user_id()
                AND app_private.can_accept_invitation(organization_id, target_user_id))
            OR (action LIKE 'iam.policy.%'
                AND app_private.has_organization_permission(organization_id, 'iam.policies.manage'))
        )
    );

COMMENT ON TABLE iam.policies IS
'Tenant-scoped custom IAM policy documents. Actions are exact permission-catalog keys; resource patterns are constrained to the owning organization/project.';
COMMENT ON TABLE iam.policy_bindings IS
'Attaches a custom IAM policy to an organization member or a scope-compatible system role.';

-- +goose Down

-- Remove the policy expression dependency before dropping its helper function.
DROP POLICY IF EXISTS iam_policy_bindings_tenant_insert ON iam.policy_bindings;

-- Preserve event history; remove only policy-management grants and policy data.
DELETE FROM iam.role_permissions
WHERE scope_type = 'organization'
  AND permission_key IN ('iam.policies.read', 'iam.policies.manage');
DELETE FROM iam.permissions
WHERE scope_type = 'organization'
  AND permission_key IN ('iam.policies.read', 'iam.policies.manage');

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
            OR (action = 'organization.invitation.accepted'
                AND target_user_id = app_private.current_user_id()
                AND app_private.can_accept_invitation(organization_id, target_user_id))
        )
    );

-- Keep the expanded event action catalogue: policy events are immutable history.



REVOKE ALL ON FUNCTION app_private.evaluate_iam_policies(UUID, UUID, UUID, TEXT, TEXT) FROM PUBLIC;
DROP FUNCTION IF EXISTS app_private.evaluate_iam_policies(UUID, UUID, UUID, TEXT, TEXT);
REVOKE ALL ON FUNCTION app_private.is_active_policy_user_target(UUID, UUID, UUID) FROM PUBLIC;
DROP FUNCTION IF EXISTS app_private.is_active_policy_user_target(UUID, UUID, UUID);
DROP TABLE IF EXISTS iam.policy_bindings;
DROP TABLE IF EXISTS iam.policies;
