-- +goose Up

-- Phase 1.4.8: force tenant isolation on organization, membership,
-- invitation, IAM binding and audit tables. Tenant identity and optional
-- organization scope are transaction-local settings set by dbscope.

CREATE SCHEMA IF NOT EXISTS app_private;
REVOKE ALL ON SCHEMA app_private FROM PUBLIC;
GRANT USAGE ON SCHEMA app_private TO mycloud_app;

-- The migration must not be applied as a superuser or BYPASSRLS role.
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
        RAISE EXCEPTION 'MyCloud tenant RLS migration must run as a non-superuser role without BYPASSRLS (current_user=%)', current_user;
    END IF;
END;
$$;
-- +goose StatementEnd

-- Parse the organization scope. Missing or malformed context fails closed.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.current_organization_id()
RETURNS UUID
LANGUAGE plpgsql
STABLE
SET search_path = pg_catalog
AS $$
DECLARE
    raw_value TEXT;
BEGIN
    raw_value := NULLIF(current_setting('mycloud.organization_id', TRUE), '');
    IF raw_value IS NULL THEN
        RETURN NULL;
    END IF;
    BEGIN
        RETURN raw_value::UUID;
    EXCEPTION WHEN invalid_text_representation THEN
        RETURN NULL;
    END;
END;
$$;
-- +goose StatementEnd

-- The invitation token hash is placed in transaction-local context only for
-- the acceptance lookup. It is never persisted as a session setting.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.current_invitation_token_hash()
RETURNS BYTEA
LANGUAGE plpgsql
STABLE
SET search_path = pg_catalog
AS $$
DECLARE
    raw_value TEXT;
BEGIN
    raw_value := NULLIF(current_setting('mycloud.invitation_token_hash', TRUE), '');
    IF raw_value IS NULL OR raw_value !~ '^[0-9a-fA-F]{64}$' THEN
        RETURN NULL;
    END IF;
    RETURN decode(raw_value, 'hex');
EXCEPTION WHEN OTHERS THEN
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- The following SECURITY DEFINER helpers are transferred to mycloud_rls by
-- scripts/transfer-db-ownership.sql. That role is NOLOGIN and has BYPASSRLS;
-- it has SELECT only on the tables needed by these functions.
-- Every function fixes search_path to pg_catalog and fully qualifies objects.

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.is_active_organization_member(target_organization_id UUID)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT EXISTS (
        SELECT 1
          FROM identity.users u
          JOIN tenancy.organization_memberships om ON om.user_id = u.id
          JOIN tenancy.organizations o ON o.id = om.organization_id
         WHERE u.id = app_private.current_user_id()
           AND u.status = 'active'
           AND om.organization_id = target_organization_id
           AND om.status = 'active'
           AND o.status = 'active'
    );
$$;
-- +goose StatementEnd

-- Bootstrap access is limited to the user who created the organization. It
-- permits the first owner-membership and owner-role rows to be inserted.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.is_organization_creator(target_organization_id UUID)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT EXISTS (
        SELECT 1
          FROM tenancy.organizations o
         WHERE o.id = target_organization_id
           AND o.created_by_user_id = app_private.current_user_id()
    );
$$;
-- +goose StatementEnd

-- Organization management permission is the common gate for membership,
-- invitation and organization-scoped role-binding operations.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_manage_organization(target_organization_id UUID)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT app_private.has_organization_permission(
        target_organization_id,
        'organizations.members.manage'
    );
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_update_organization(target_organization_id UUID)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT app_private.has_organization_permission(
        target_organization_id,
        'organizations.update'
    );
$$;
-- +goose StatementEnd

-- A recipient is authenticated by BOTH the invitation token hash and the
-- verified email on the current local identity. Token possession alone is
-- never enough to accept an invitation for a different identity.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.is_invitation_recipient(
    target_organization_id UUID,
    target_email TEXT
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT EXISTS (
        SELECT 1
          FROM tenancy.invitations i
          JOIN identity.users u ON u.id = app_private.current_user_id()
         WHERE i.organization_id = target_organization_id
           AND i.token_hash = app_private.current_invitation_token_hash()
           AND i.email = lower(btrim(target_email))
           AND lower(u.email) = i.email
           AND u.email_verified = TRUE
           AND u.status = 'active'
           AND i.status = 'pending'
    );
$$;
-- +goose StatementEnd

-- RLS UPDATE policies evaluate the old row in USING and the proposed row in
-- WITH CHECK. This identity predicate deliberately does not require the
-- invitation row to remain pending: the trigger below validates the old
-- pending state and restricts the transition to accepted/expired. The passed
-- new-row hash must still equal the transaction-local token digest.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.matches_invitation_recipient_identity(
    target_email TEXT,
    target_token_hash BYTEA
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT target_token_hash IS NOT NULL
       AND target_token_hash = app_private.current_invitation_token_hash()
       AND EXISTS (
            SELECT 1
              FROM identity.users u
             WHERE u.id = app_private.current_user_id()
               AND u.status = 'active'
               AND u.email_verified = TRUE
               AND lower(u.email) = lower(btrim(target_email))
       );
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_accept_invitation(
    target_organization_id UUID,
    target_user_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT target_user_id = app_private.current_user_id()
       AND EXISTS (
            SELECT 1
              FROM tenancy.invitations i
              JOIN tenancy.organizations o ON o.id = i.organization_id
              JOIN identity.users u ON u.id = target_user_id
             WHERE i.organization_id = target_organization_id
               AND o.status = 'active' 
               AND i.token_hash = app_private.current_invitation_token_hash()
               AND i.status = 'pending'
               AND i.expires_at > statement_timestamp()
               AND i.email = lower(u.email)
               AND u.email_verified = TRUE
               AND u.status = 'active'
       );
$$;
-- +goose StatementEnd

-- Invitation acceptance may create only the exact organization role stored
-- on the token-backed invitation. This prevents a caller from swapping the
-- invited member role for owner/admin in a direct SQL statement.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_accept_invitation_role(
    target_organization_id UUID,
    target_user_id UUID,
    target_role_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT target_user_id = app_private.current_user_id()
       AND EXISTS (
            SELECT 1
              FROM tenancy.invitations i
              JOIN tenancy.organizations o ON o.id = i.organization_id
              JOIN identity.users u ON u.id = target_user_id
             WHERE i.organization_id = target_organization_id
               AND o.status = 'active' 
               AND i.role_id = target_role_id
               AND i.scope_type = 'organization'
               AND i.token_hash = app_private.current_invitation_token_hash()
               AND i.status = 'pending'
               AND i.expires_at > statement_timestamp()
               AND i.email = lower(u.email)
               AND u.email_verified = TRUE
               AND u.status = 'active'
       );
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.has_current_invitation_token_for_organization(
    target_organization_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT EXISTS (
        SELECT 1
          FROM tenancy.invitations i
          JOIN tenancy.organizations o ON o.id = i.organization_id
          JOIN identity.users u
            ON u.id = app_private.current_user_id()
         WHERE i.organization_id = target_organization_id
           AND o.status = 'active' 
           AND i.token_hash = app_private.current_invitation_token_hash()
           AND i.status = 'pending'
           AND i.expires_at > statement_timestamp()
           AND lower(u.email) = i.email
           AND u.email_verified = TRUE
           AND u.status = 'active'
    );
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.is_project_creator(
    target_organization_id UUID,
    target_project_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT EXISTS (
        SELECT 1
          FROM tenancy.projects p
         WHERE p.organization_id = target_organization_id
           AND p.id = target_project_id
           AND p.created_by_user_id = app_private.current_user_id()
    );
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_manage_project_members(
    target_organization_id UUID,
    target_project_id UUID
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT app_private.can_manage_organization(target_organization_id)
        OR app_private.has_project_permission(
            target_organization_id,
            target_project_id,
            'projects.members.manage'
        );
$$;
-- +goose StatementEnd

-- Role-binding writes have their own IAM permission keys. Membership
-- management must not implicitly grant the ability to reassign IAM roles.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_manage_organization_role_bindings(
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
        'iam.role_bindings.manage'
    );
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_manage_project_role_bindings(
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
        'iam.role_bindings.manage'
    );
$$;
-- +goose StatementEnd

-- Role-binding managers may grant normal organization roles, but only an
-- organization owner (the role carrying organizations.delete) may grant or
-- modify an owner binding. This prevents an admin from promoting themselves
-- or another member to owner through direct SQL.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_manage_organization_role_binding(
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
           AND app_private.can_manage_organization_role_bindings(target_organization_id)
           AND (
                r.role_key <> 'owner'
                OR app_private.has_organization_permission(
                    target_organization_id, 'organizations.delete'
                )
           )
    );
$$;
-- +goose StatementEnd

-- Invitations can grant only the roles supported by the invitation API.
-- Owners may invite admins; owners and admins may invite members/billing admins.
-- No invitation can grant or transfer the owner role.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_invite_organization_role(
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
           AND r.role_key IN ('admin', 'member', 'billing_admin')
           AND (
                (r.role_key = 'admin'
                    AND app_private.has_organization_permission(
                        target_organization_id, 'organizations.delete'
                    ))
                OR
                (r.role_key IN ('member', 'billing_admin')
                    AND app_private.can_manage_organization(target_organization_id))
           )
    );
$$;
-- +goose StatementEnd

-- The worker validates a pending invitation without receiving direct SELECT
-- privileges on tenant tables. This function has explicit input parameters and
-- does not depend on caller-controlled GUC values.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.is_current_invitation(
    target_invitation_id UUID,
    target_organization_id UUID,
    target_email TEXT,
    target_token_hash BYTEA
)
RETURNS BOOLEAN
LANGUAGE sql
STABLE
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
    SELECT EXISTS (
        SELECT 1
          FROM tenancy.invitations i
          JOIN tenancy.organizations o ON o.id = i.organization_id
         WHERE i.id = target_invitation_id
           AND i.organization_id = target_organization_id
           AND i.email = target_email
           AND i.token_hash = target_token_hash
           AND i.status = 'pending'
           AND i.expires_at > statement_timestamp()
           AND o.status = 'active'
    );
$$;
-- +goose StatementEnd

-- Invitees may only transition their own token-backed pending row to accepted
-- or expired. Organization managers retain their existing administrative
-- behavior. This trigger protects immutable invitation columns even though the
-- API needs UPDATE privileges for the acceptance state transition.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.guard_invitation_recipient_update()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog
AS $$
BEGIN
    IF app_private.can_manage_organization(OLD.organization_id) THEN
        RETURN NEW;
    END IF;

    IF NOT app_private.is_invitation_recipient(OLD.organization_id, OLD.email) THEN
        RAISE EXCEPTION 'invitation update is not authorized'
            USING ERRCODE = '42501';
    END IF;

    IF NEW.id IS DISTINCT FROM OLD.id
       OR NEW.organization_id IS DISTINCT FROM OLD.organization_id
       OR NEW.email IS DISTINCT FROM OLD.email
       OR NEW.role_id IS DISTINCT FROM OLD.role_id
       OR NEW.scope_type IS DISTINCT FROM OLD.scope_type
       OR NEW.token_hash IS DISTINCT FROM OLD.token_hash
       OR NEW.invited_by_user_id IS DISTINCT FROM OLD.invited_by_user_id
       OR NEW.expires_at IS DISTINCT FROM OLD.expires_at
       OR NEW.revoked_by_user_id IS DISTINCT FROM OLD.revoked_by_user_id
       OR NEW.revoked_at IS DISTINCT FROM OLD.revoked_at
       OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
        RAISE EXCEPTION 'invitation recipient cannot change immutable metadata'
            USING ERRCODE = '42501';
    END IF;

    IF NEW.status = 'accepted' THEN
        IF OLD.status <> 'pending'
           OR NEW.accepted_by_user_id IS DISTINCT FROM app_private.current_user_id()
           OR NEW.accepted_at IS NULL
           OR NEW.accepted_at < OLD.created_at
           OR OLD.expires_at <= clock_timestamp()
           OR NEW.accepted_at > OLD.expires_at
           OR NEW.accepted_at > clock_timestamp()
           OR NEW.expired_at IS NOT NULL THEN
            RAISE EXCEPTION 'invalid invitation acceptance transition'
                USING ERRCODE = '42501';
        END IF;
    ELSIF NEW.status = 'expired' THEN
        IF OLD.status <> 'pending'
           OR OLD.expires_at > clock_timestamp()
           OR NEW.expired_at IS NULL
           OR NEW.expired_at < OLD.expires_at
           OR NEW.expired_at > clock_timestamp()
           OR NEW.accepted_by_user_id IS NOT NULL
           OR NEW.accepted_at IS NOT NULL THEN
            RAISE EXCEPTION 'invalid invitation expiry transition'
                USING ERRCODE = '42501';
        END IF;
    ELSE
        RAISE EXCEPTION 'invitation recipient may only accept or expire an invitation'
            USING ERRCODE = '42501';
    END IF;

    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- Revoke implicit PUBLIC execution on every helper. API and worker access is
-- granted explicitly below; only mycloud_rls owns the SECURITY DEFINER helpers.
REVOKE ALL ON FUNCTION app_private.current_organization_id() FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.current_invitation_token_hash() FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.is_active_organization_member(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.is_organization_creator(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_manage_organization(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_update_organization(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.is_invitation_recipient(UUID, TEXT) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.matches_invitation_recipient_identity(TEXT, BYTEA) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_accept_invitation(UUID, UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_accept_invitation_role(UUID, UUID, UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.has_current_invitation_token_for_organization(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.is_project_creator(UUID, UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_manage_project_members(UUID, UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_manage_organization_role_bindings(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_manage_organization_role_binding(UUID, UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_invite_organization_role(UUID, UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_manage_project_role_bindings(UUID, UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.is_current_invitation(UUID, UUID, TEXT, BYTEA) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.guard_invitation_recipient_update() FROM PUBLIC;

GRANT EXECUTE ON FUNCTION app_private.current_organization_id() TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.current_invitation_token_hash() TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.is_active_organization_member(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.is_organization_creator(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_manage_organization(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_update_organization(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.is_invitation_recipient(UUID, TEXT) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.matches_invitation_recipient_identity(TEXT, BYTEA) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_accept_invitation(UUID, UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_accept_invitation_role(UUID, UUID, UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.has_current_invitation_token_for_organization(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.is_project_creator(UUID, UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_manage_project_members(UUID, UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_manage_organization_role_bindings(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_manage_organization_role_binding(UUID, UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_invite_organization_role(UUID, UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_manage_project_role_bindings(UUID, UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.is_current_invitation(UUID, UUID, TEXT, BYTEA) TO mycloud_worker;

-- Projects already use forced RLS from migration 00008. Add an explicit
-- maintenance policy for the NOLOGIN migration owner so controlled cleanup
-- and migrations remain possible without granting runtime bypass privileges.
DROP POLICY IF EXISTS projects_owner_maintenance ON tenancy.projects;
CREATE POLICY projects_owner_maintenance ON tenancy.projects
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);

-- Organizations
ALTER TABLE tenancy.organizations ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenancy.organizations FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS organizations_owner_maintenance ON tenancy.organizations;
CREATE POLICY organizations_owner_maintenance ON tenancy.organizations
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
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
DROP POLICY IF EXISTS organizations_tenant_insert ON tenancy.organizations;
CREATE POLICY organizations_tenant_insert ON tenancy.organizations
    FOR INSERT TO mycloud_app
    WITH CHECK (app_private.current_organization_id() IS NULL
        AND created_by_user_id = app_private.current_user_id());
DROP POLICY IF EXISTS organizations_tenant_update ON tenancy.organizations;
CREATE POLICY organizations_tenant_update ON tenancy.organizations
    FOR UPDATE TO mycloud_app
    USING (app_private.can_update_organization(id))
    WITH CHECK (app_private.can_update_organization(id));

-- Organization memberships
ALTER TABLE tenancy.organization_memberships ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenancy.organization_memberships FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS organization_memberships_owner_maintenance ON tenancy.organization_memberships;
CREATE POLICY organization_memberships_owner_maintenance ON tenancy.organization_memberships
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
DROP POLICY IF EXISTS organization_memberships_tenant_select ON tenancy.organization_memberships;
CREATE POLICY organization_memberships_tenant_select ON tenancy.organization_memberships
    FOR SELECT TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            user_id = app_private.current_user_id()
            OR app_private.can_manage_organization(organization_id)
            OR app_private.is_organization_creator(organization_id)
        )
    );
DROP POLICY IF EXISTS organization_memberships_tenant_insert ON tenancy.organization_memberships;
CREATE POLICY organization_memberships_tenant_insert ON tenancy.organization_memberships
    FOR INSERT TO mycloud_app
    WITH CHECK (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
        (app_private.is_organization_creator(organization_id)
            AND user_id = app_private.current_user_id()
            AND status = 'active')
        OR app_private.can_accept_invitation(organization_id, user_id)
        OR app_private.can_manage_organization(organization_id)
        )
    );
DROP POLICY IF EXISTS organization_memberships_tenant_update ON tenancy.organization_memberships;
CREATE POLICY organization_memberships_tenant_update ON tenancy.organization_memberships
    FOR UPDATE TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            app_private.can_manage_organization(organization_id)
            OR app_private.can_accept_invitation(organization_id, user_id)
        )
    )
    WITH CHECK (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            app_private.can_manage_organization(organization_id)
            OR app_private.can_accept_invitation(organization_id, user_id)
        )
    );
DROP POLICY IF EXISTS organization_memberships_tenant_delete ON tenancy.organization_memberships;
CREATE POLICY organization_memberships_tenant_delete ON tenancy.organization_memberships
    FOR DELETE TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND app_private.can_manage_organization(organization_id)
    );

-- Project memberships
ALTER TABLE tenancy.project_memberships ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenancy.project_memberships FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS project_memberships_owner_maintenance ON tenancy.project_memberships;
CREATE POLICY project_memberships_owner_maintenance ON tenancy.project_memberships
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
DROP POLICY IF EXISTS project_memberships_tenant_select ON tenancy.project_memberships;
CREATE POLICY project_memberships_tenant_select ON tenancy.project_memberships
    FOR SELECT TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            user_id = app_private.current_user_id()
            OR app_private.can_manage_project_members(organization_id, project_id)
        )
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
DROP POLICY IF EXISTS project_memberships_tenant_delete ON tenancy.project_memberships;
CREATE POLICY project_memberships_tenant_delete ON tenancy.project_memberships
    FOR DELETE TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND app_private.can_manage_project_members(organization_id, project_id)
    );

-- Invitations
ALTER TABLE tenancy.invitations ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenancy.invitations FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS invitations_owner_maintenance ON tenancy.invitations;
CREATE POLICY invitations_owner_maintenance ON tenancy.invitations
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
DROP POLICY IF EXISTS invitations_tenant_select ON tenancy.invitations;
CREATE POLICY invitations_tenant_select ON tenancy.invitations
    FOR SELECT TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            app_private.can_manage_organization(organization_id)
            OR app_private.is_invitation_recipient(organization_id, email)
        )
    );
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
DROP POLICY IF EXISTS invitations_tenant_update ON tenancy.invitations;
CREATE POLICY invitations_tenant_update ON tenancy.invitations
    FOR UPDATE TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            app_private.can_manage_organization(organization_id)
            OR app_private.is_invitation_recipient(organization_id, email)
        )
    )
    WITH CHECK (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            app_private.can_manage_organization(organization_id)
            OR app_private.matches_invitation_recipient_identity(
                email, token_hash
            )
        )
    );

CREATE TRIGGER trg_guard_invitation_recipient_update
BEFORE UPDATE ON tenancy.invitations
FOR EACH ROW EXECUTE FUNCTION app_private.guard_invitation_recipient_update();

-- IAM role bindings
ALTER TABLE iam.role_bindings ENABLE ROW LEVEL SECURITY;
ALTER TABLE iam.role_bindings FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS role_bindings_owner_maintenance ON iam.role_bindings;
CREATE POLICY role_bindings_owner_maintenance ON iam.role_bindings
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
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
                organization_id, project_id, 'projects.read'
            )
            )
        )
    );
DROP POLICY IF EXISTS role_bindings_tenant_insert ON iam.role_bindings;
CREATE POLICY role_bindings_tenant_insert ON iam.role_bindings
    FOR INSERT TO mycloud_app
    WITH CHECK (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
        (
            scope_type = 'organization'
            AND app_private.can_manage_organization_role_binding(organization_id, role_id)
        )
        OR (
            scope_type = 'project'
            AND project_id IS NOT NULL
            AND (
                app_private.can_manage_organization_role_bindings(organization_id)
                OR app_private.can_manage_project_role_bindings(organization_id, project_id)
            )
        )
        OR (
            scope_type = 'organization'
            AND project_id IS NULL
            AND user_id = app_private.current_user_id()
            AND app_private.is_organization_creator(organization_id)
            AND role_id = (
                SELECT r.id FROM iam.roles r
                WHERE r.scope_type = 'organization' AND r.role_key = 'owner'
            )
        )
        OR (
            scope_type = 'project'
            AND project_id IS NOT NULL
            AND user_id = app_private.current_user_id()
            AND app_private.is_project_creator(organization_id, project_id)
            AND role_id = (
                SELECT r.id FROM iam.roles r
                WHERE r.scope_type = 'project' AND r.role_key = 'admin'
            )
        )
        OR (
            scope_type = 'organization'
            AND user_id = app_private.current_user_id()
            AND app_private.can_accept_invitation_role(organization_id, user_id, role_id)
        )
        )
    );
DROP POLICY IF EXISTS role_bindings_tenant_update ON iam.role_bindings;
CREATE POLICY role_bindings_tenant_update ON iam.role_bindings
    FOR UPDATE TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            (scope_type = 'organization'
                AND app_private.can_manage_organization_role_binding(organization_id, role_id))
            OR (scope_type = 'project' AND project_id IS NOT NULL AND (
                app_private.can_manage_organization_role_bindings(organization_id)
                OR app_private.can_manage_project_role_bindings(organization_id, project_id)
            ))
        )
    )
    WITH CHECK (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
            (scope_type = 'organization'
                AND app_private.can_manage_organization_role_binding(organization_id, role_id))
            OR (scope_type = 'project' AND project_id IS NOT NULL AND (
                app_private.can_manage_organization_role_bindings(organization_id)
                OR app_private.can_manage_project_role_bindings(organization_id, project_id)
            ))
        )
    );
DROP POLICY IF EXISTS role_bindings_tenant_delete ON iam.role_bindings;
CREATE POLICY role_bindings_tenant_delete ON iam.role_bindings
    FOR DELETE TO mycloud_app
    USING (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND (
        (
            scope_type = 'organization'
            AND app_private.can_manage_organization_role_binding(organization_id, role_id)
        )
        OR (
            scope_type = 'project'
            AND project_id IS NOT NULL
            AND (
                app_private.can_manage_organization_role_bindings(organization_id)
                OR app_private.can_manage_project_role_bindings(organization_id, project_id)
            )
        )
        OR (user_id = app_private.current_user_id()
            AND app_private.can_accept_invitation(organization_id, user_id))
        )
    );

-- Audit events remain append-only. RLS scopes visibility and insertion; the
-- existing BEFORE UPDATE/DELETE and BEFORE TRUNCATE triggers remain in force.
ALTER TABLE audit.events ENABLE ROW LEVEL SECURITY;
ALTER TABLE audit.events FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS audit_events_owner_maintenance ON audit.events;
CREATE POLICY audit_events_owner_maintenance ON audit.events
    FOR ALL TO mycloud_owner USING (TRUE) WITH CHECK (TRUE);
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
DROP POLICY IF EXISTS audit_events_tenant_insert ON audit.events;
CREATE POLICY audit_events_tenant_insert ON audit.events
    FOR INSERT TO mycloud_app
    WITH CHECK (
        (app_private.current_organization_id() IS NULL
            OR organization_id = app_private.current_organization_id())
        AND actor_user_id = app_private.current_user_id()
        AND app_private.can_manage_organization(organization_id)
    );

COMMENT ON TABLE tenancy.organizations IS
'Forced tenant RLS. Application transactions must set mycloud.user_id using dbscope.';
COMMENT ON TABLE tenancy.organization_memberships IS
'Forced tenant RLS. Users can read their own membership; organization managers can administer memberships.';
COMMENT ON TABLE tenancy.project_memberships IS
'Forced tenant RLS. Users can read their own project membership; organization or project managers can administer memberships.';
COMMENT ON TABLE tenancy.invitations IS
'Forced tenant RLS. Managers administer invitations; recipients can access only a token-backed invitation matching their verified identity.';
COMMENT ON TABLE iam.role_bindings IS
'Forced tenant RLS. Role bindings are visible to their subject and authorized tenant/project managers.';
COMMENT ON TABLE audit.events IS
'Forced tenant RLS and append-only audit history.';

-- +goose Down

DROP POLICY IF EXISTS projects_owner_maintenance ON tenancy.projects;
DROP TRIGGER IF EXISTS trg_guard_invitation_recipient_update ON tenancy.invitations;

DROP POLICY IF EXISTS audit_events_tenant_insert ON audit.events;
DROP POLICY IF EXISTS audit_events_tenant_select ON audit.events;
DROP POLICY IF EXISTS audit_events_owner_maintenance ON audit.events;
ALTER TABLE audit.events NO FORCE ROW LEVEL SECURITY;
ALTER TABLE audit.events DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS role_bindings_tenant_delete ON iam.role_bindings;
DROP POLICY IF EXISTS role_bindings_tenant_update ON iam.role_bindings;
DROP POLICY IF EXISTS role_bindings_tenant_insert ON iam.role_bindings;
DROP POLICY IF EXISTS role_bindings_tenant_select ON iam.role_bindings;
DROP POLICY IF EXISTS role_bindings_owner_maintenance ON iam.role_bindings;
ALTER TABLE iam.role_bindings NO FORCE ROW LEVEL SECURITY;
ALTER TABLE iam.role_bindings DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS invitations_tenant_update ON tenancy.invitations;
DROP POLICY IF EXISTS invitations_tenant_insert ON tenancy.invitations;
DROP POLICY IF EXISTS invitations_tenant_select ON tenancy.invitations;
DROP POLICY IF EXISTS invitations_owner_maintenance ON tenancy.invitations;
ALTER TABLE tenancy.invitations NO FORCE ROW LEVEL SECURITY;
ALTER TABLE tenancy.invitations DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS project_memberships_tenant_delete ON tenancy.project_memberships;
DROP POLICY IF EXISTS project_memberships_tenant_update ON tenancy.project_memberships;
DROP POLICY IF EXISTS project_memberships_tenant_insert ON tenancy.project_memberships;
DROP POLICY IF EXISTS project_memberships_tenant_select ON tenancy.project_memberships;
DROP POLICY IF EXISTS project_memberships_owner_maintenance ON tenancy.project_memberships;
ALTER TABLE tenancy.project_memberships NO FORCE ROW LEVEL SECURITY;
ALTER TABLE tenancy.project_memberships DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS organization_memberships_tenant_delete ON tenancy.organization_memberships;
DROP POLICY IF EXISTS organization_memberships_tenant_update ON tenancy.organization_memberships;
DROP POLICY IF EXISTS organization_memberships_tenant_insert ON tenancy.organization_memberships;
DROP POLICY IF EXISTS organization_memberships_tenant_select ON tenancy.organization_memberships;
DROP POLICY IF EXISTS organization_memberships_owner_maintenance ON tenancy.organization_memberships;
ALTER TABLE tenancy.organization_memberships NO FORCE ROW LEVEL SECURITY;
ALTER TABLE tenancy.organization_memberships DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS organizations_tenant_update ON tenancy.organizations;
DROP POLICY IF EXISTS organizations_tenant_insert ON tenancy.organizations;
DROP POLICY IF EXISTS organizations_tenant_select ON tenancy.organizations;
DROP POLICY IF EXISTS organizations_owner_maintenance ON tenancy.organizations;
ALTER TABLE tenancy.organizations NO FORCE ROW LEVEL SECURITY;
ALTER TABLE tenancy.organizations DISABLE ROW LEVEL SECURITY;

DROP FUNCTION IF EXISTS app_private.guard_invitation_recipient_update();
DROP FUNCTION IF EXISTS app_private.is_current_invitation(UUID, UUID, TEXT, BYTEA);
DROP FUNCTION IF EXISTS app_private.can_manage_project_role_bindings(UUID, UUID);
DROP FUNCTION IF EXISTS app_private.can_invite_organization_role(UUID, UUID);
DROP FUNCTION IF EXISTS app_private.can_manage_organization_role_binding(UUID, UUID);
DROP FUNCTION IF EXISTS app_private.can_manage_organization_role_bindings(UUID);
DROP FUNCTION IF EXISTS app_private.can_manage_project_members(UUID, UUID);
DROP FUNCTION IF EXISTS app_private.is_project_creator(UUID, UUID);
DROP FUNCTION IF EXISTS app_private.has_current_invitation_token_for_organization(UUID);
DROP FUNCTION IF EXISTS app_private.can_accept_invitation_role(UUID, UUID, UUID);
DROP FUNCTION IF EXISTS app_private.can_accept_invitation(UUID, UUID);
DROP FUNCTION IF EXISTS app_private.matches_invitation_recipient_identity(TEXT, BYTEA);
DROP FUNCTION IF EXISTS app_private.is_invitation_recipient(UUID, TEXT);
DROP FUNCTION IF EXISTS app_private.can_update_organization(UUID);
DROP FUNCTION IF EXISTS app_private.can_manage_organization(UUID);
DROP FUNCTION IF EXISTS app_private.is_organization_creator(UUID);
DROP FUNCTION IF EXISTS app_private.is_active_organization_member(UUID);
DROP FUNCTION IF EXISTS app_private.current_invitation_token_hash();
DROP FUNCTION IF EXISTS app_private.current_organization_id();
