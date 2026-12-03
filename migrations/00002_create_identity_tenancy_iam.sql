
-- +goose Up

CREATE SCHEMA IF NOT EXISTS identity;
CREATE SCHEMA IF NOT EXISTS tenancy;
CREATE SCHEMA IF NOT EXISTS iam;

-- =============================================
-- IDENTITY
-- Local representation of external OIDC users.
-- Never store user passwords here.
-- =============================================

CREATE TABLE identity.users (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    issuer TEXT NOT NULL,
    subject TEXT NOT NULL,

    email TEXT,
    email_verified BOOLEAN NOT NULL DEFAULT FALSE,
    display_name TEXT,

    status TEXT NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'suspended', 'deleted')),

    last_authenticated_at TIMESTAMPTZ,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT uq_identity_issuer_subject
        UNIQUE (issuer, subject)
);

CREATE INDEX idx_identity_users_email
    ON identity.users (LOWER(email))
    WHERE email IS NOT NULL;


-- =============================================
-- ORGANIZATIONS
-- Top-level customer tenant.
-- =============================================

CREATE TABLE tenancy.organizations (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    name VARCHAR(150) NOT NULL,
    slug VARCHAR(63) NOT NULL,

    status TEXT NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'suspended', 'deleted')),

    created_by_user_id UUID NOT NULL
        REFERENCES identity.users(id) ON DELETE RESTRICT,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT uq_organization_slug UNIQUE (slug),

    CONSTRAINT ck_organization_slug
        CHECK (slug ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$')
);


-- =============================================
-- ORGANIZATION MEMBERSHIPS
-- A user must belong to an organization before
-- becoming a project member.
-- =============================================

CREATE TABLE tenancy.organization_memberships (
    organization_id UUID NOT NULL
        REFERENCES tenancy.organizations(id) ON DELETE CASCADE,

    user_id UUID NOT NULL
        REFERENCES identity.users(id) ON DELETE RESTRICT,

    status TEXT NOT NULL DEFAULT 'active'
        CHECK (status IN ('pending', 'active', 'suspended', 'removed')),

    joined_at TIMESTAMPTZ,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    PRIMARY KEY (organization_id, user_id)
);

CREATE INDEX idx_org_memberships_user
    ON tenancy.organization_memberships(user_id);


-- =============================================
-- PROJECTS
-- Resources will belong to projects.
-- =============================================

CREATE TABLE tenancy.projects (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    organization_id UUID NOT NULL
        REFERENCES tenancy.organizations(id) ON DELETE RESTRICT,

    name VARCHAR(150) NOT NULL,
    slug VARCHAR(63) NOT NULL,

    status TEXT NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'suspended', 'deleted')),

    created_by_user_id UUID NOT NULL
        REFERENCES identity.users(id) ON DELETE RESTRICT,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT uq_project_org_slug
        UNIQUE (organization_id, slug),

    CONSTRAINT uq_project_org_id
        UNIQUE (organization_id, id),

    CONSTRAINT ck_project_slug
        CHECK (slug ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$')
);

CREATE INDEX idx_projects_organization
    ON tenancy.projects(organization_id);


-- =============================================
-- PROJECT MEMBERSHIPS
-- Project members must first be organization
-- members. Composite FK enforces this.
-- =============================================

CREATE TABLE tenancy.project_memberships (
    organization_id UUID NOT NULL,
    project_id UUID NOT NULL,
    user_id UUID NOT NULL,

    status TEXT NOT NULL DEFAULT 'active'
        CHECK (status IN ('pending', 'active', 'suspended', 'removed')),

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    PRIMARY KEY (organization_id, project_id, user_id),

    FOREIGN KEY (organization_id, project_id)
        REFERENCES tenancy.projects(organization_id, id)
        ON DELETE CASCADE,

    FOREIGN KEY (organization_id, user_id)
        REFERENCES tenancy.organization_memberships(organization_id, user_id)
        ON DELETE CASCADE
);

CREATE INDEX idx_project_memberships_user
    ON tenancy.project_memberships(organization_id, user_id);


-- =============================================
-- IAM ROLES
-- System-defined roles, separated by scope.
-- =============================================

CREATE TABLE iam.roles (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    scope_type TEXT NOT NULL
        CHECK (scope_type IN ('organization', 'project')),

    role_key TEXT NOT NULL,
    display_name TEXT NOT NULL,

    is_system BOOLEAN NOT NULL DEFAULT FALSE,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    UNIQUE (scope_type, role_key),
    UNIQUE (id, scope_type)
);


-- =============================================
-- IAM PERMISSIONS
-- =============================================

CREATE TABLE iam.permissions (
    scope_type TEXT NOT NULL
        CHECK (scope_type IN ('organization', 'project')),

    permission_key TEXT NOT NULL,
    description TEXT NOT NULL,

    PRIMARY KEY (scope_type, permission_key)
);


-- =============================================
-- ROLE PERMISSIONS
-- =============================================

CREATE TABLE iam.role_permissions (
    scope_type TEXT NOT NULL,
    role_id UUID NOT NULL,
    permission_key TEXT NOT NULL,

    PRIMARY KEY (scope_type, role_id, permission_key),

    FOREIGN KEY (role_id, scope_type)
        REFERENCES iam.roles(id, scope_type)
        ON DELETE CASCADE,

    FOREIGN KEY (scope_type, permission_key)
        REFERENCES iam.permissions(scope_type, permission_key)
        ON DELETE CASCADE
);


-- =============================================
-- ROLE BINDINGS
-- Assign roles to users at organization or
-- project scope.
-- =============================================

CREATE TABLE iam.role_bindings (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    organization_id UUID NOT NULL,
    project_id UUID,

    user_id UUID NOT NULL,

    scope_type TEXT NOT NULL
        CHECK (scope_type IN ('organization', 'project')),

    role_id UUID NOT NULL,

    granted_by_user_id UUID
        REFERENCES identity.users(id) ON DELETE RESTRICT,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    CONSTRAINT ck_role_binding_scope
        CHECK (
            (scope_type = 'organization' AND project_id IS NULL)
            OR
            (scope_type = 'project' AND project_id IS NOT NULL)
        ),

    FOREIGN KEY (organization_id, user_id)
        REFERENCES tenancy.organization_memberships(organization_id, user_id)
        ON DELETE CASCADE,

    FOREIGN KEY (organization_id, project_id, user_id)
        REFERENCES tenancy.project_memberships(organization_id, project_id, user_id)
        ON DELETE CASCADE,

    FOREIGN KEY (role_id, scope_type)
        REFERENCES iam.roles(id, scope_type)
        ON DELETE RESTRICT
);

CREATE UNIQUE INDEX uq_org_role_binding
    ON iam.role_bindings(organization_id, user_id, role_id)
    WHERE scope_type = 'organization';

CREATE UNIQUE INDEX uq_project_role_binding
    ON iam.role_bindings(organization_id, project_id, user_id, role_id)
    WHERE scope_type = 'project';

CREATE INDEX idx_role_bindings_user_org
    ON iam.role_bindings(user_id, organization_id);


-- =============================================
-- SYSTEM ROLES
-- =============================================

INSERT INTO iam.roles (scope_type, role_key, display_name, is_system)
VALUES
    ('organization', 'owner', 'Organization Owner', TRUE),
    ('organization', 'admin', 'Organization Administrator', TRUE),
    ('organization', 'member', 'Organization Member', TRUE),
    ('organization', 'billing_admin', 'Billing Administrator', TRUE),

    ('project', 'admin', 'Project Administrator', TRUE),
    ('project', 'developer', 'Project Developer', TRUE),
    ('project', 'viewer', 'Project Viewer', TRUE)
ON CONFLICT (scope_type, role_key) DO NOTHING;


-- =============================================
-- ORGANIZATION PERMISSIONS
-- =============================================

INSERT INTO iam.permissions (scope_type, permission_key, description)
VALUES
    ('organization', 'organizations.read', 'Read organization'),
    ('organization', 'organizations.update', 'Update organization'),
    ('organization', 'organizations.delete', 'Delete organization'),
    ('organization', 'organizations.members.manage', 'Manage organization members'),

    ('organization', 'projects.create', 'Create projects'),
    ('organization', 'projects.read', 'Read organization projects'),
    ('organization', 'projects.update', 'Update projects'),
    ('organization', 'projects.delete', 'Delete projects'),

    ('organization', 'iam.role_bindings.manage', 'Manage organization role bindings'),
    ('organization', 'billing.usage.read', 'Read usage information'),
    ('organization', 'billing.invoices.read', 'Read billing invoices')
ON CONFLICT DO NOTHING;


-- =============================================
-- PROJECT PERMISSIONS
-- =============================================

INSERT INTO iam.permissions (scope_type, permission_key, description)
VALUES
    ('project', 'projects.read', 'Read project'),
    ('project', 'projects.update', 'Update project'),
    ('project', 'projects.members.manage', 'Manage project members'),
    ('project', 'iam.role_bindings.manage', 'Manage project role bindings'),

    ('project', 'compute.instances.create', 'Create VM'),
    ('project', 'compute.instances.read', 'Read VM'),
    ('project', 'compute.instances.start', 'Start VM'),
    ('project', 'compute.instances.stop', 'Stop VM'),
    ('project', 'compute.instances.reboot', 'Reboot VM'),
    ('project', 'compute.instances.delete', 'Delete VM'),

    ('project', 'network.networks.create', 'Create network'),
    ('project', 'network.networks.read', 'Read network'),
    ('project', 'network.networks.update', 'Update network'),
    ('project', 'network.networks.delete', 'Delete network'),

    ('project', 'storage.volumes.create', 'Create volume'),
    ('project', 'storage.volumes.read', 'Read volume'),
    ('project', 'storage.volumes.attach', 'Attach volume'),
    ('project', 'storage.volumes.detach', 'Detach volume'),
    ('project', 'storage.volumes.delete', 'Delete volume'),

    ('project', 'images.read', 'Read VM images')
ON CONFLICT DO NOTHING;


-- =============================================
-- OWNER AND ADMIN ROLE PERMISSIONS
-- =============================================

INSERT INTO iam.role_permissions (scope_type, role_id, permission_key)
SELECT
    p.scope_type,
    r.id,
    p.permission_key
FROM iam.roles r
JOIN iam.permissions p ON p.scope_type = 'organization'
WHERE r.scope_type = 'organization'
  AND r.role_key IN ('owner', 'admin')
  AND (
      r.role_key = 'owner'
      OR p.permission_key <> 'organizations.delete'
  )
ON CONFLICT DO NOTHING;


-- Organization member
INSERT INTO iam.role_permissions
    (scope_type, role_id, permission_key)
SELECT r.scope_type, r.id, p.permission_key
FROM iam.roles r
JOIN iam.permissions p ON p.scope_type = 'organization'
WHERE r.role_key = 'member'
  AND r.scope_type = 'organization'
  AND p.permission_key IN (
      'organizations.read',
      'projects.read'
  )
ON CONFLICT DO NOTHING;


-- Billing administrator
INSERT INTO iam.role_permissions
    (scope_type, role_id, permission_key)
SELECT r.scope_type, r.id, p.permission_key
FROM iam.roles r
JOIN iam.permissions p ON p.scope_type = 'organization'
WHERE r.role_key = 'billing_admin'
  AND r.scope_type = 'organization'
  AND p.permission_key IN (
      'organizations.read',
      'billing.usage.read',
      'billing.invoices.read'
  )
ON CONFLICT DO NOTHING;


-- Project administrator
INSERT INTO iam.role_permissions
    (scope_type, role_id, permission_key)
SELECT r.scope_type, r.id, p.permission_key
FROM iam.roles r
JOIN iam.permissions p ON p.scope_type = 'project'
WHERE r.role_key = 'admin'
  AND r.scope_type = 'project'
ON CONFLICT DO NOTHING;


-- Project developer
INSERT INTO iam.role_permissions
    (scope_type, role_id, permission_key)
SELECT r.scope_type, r.id, p.permission_key
FROM iam.roles r
JOIN iam.permissions p ON p.scope_type = 'project'
WHERE r.role_key = 'developer'
  AND r.scope_type = 'project'
  AND p.permission_key IN (
      'projects.read',
      'compute.instances.create',
      'compute.instances.read',
      'compute.instances.start',
      'compute.instances.stop',
      'compute.instances.reboot',
      'network.networks.read',
      'storage.volumes.create',
      'storage.volumes.read',
      'storage.volumes.attach',
      'storage.volumes.detach',
      'images.read'
  )
ON CONFLICT DO NOTHING;


-- Project viewer
INSERT INTO iam.role_permissions
    (scope_type, role_id, permission_key)
SELECT r.scope_type, r.id, p.permission_key
FROM iam.roles r
JOIN iam.permissions p ON p.scope_type = 'project'
WHERE r.role_key = 'viewer'
  AND r.scope_type = 'project'
  AND p.permission_key IN (
      'projects.read',
      'compute.instances.read',
      'network.networks.read',
      'storage.volumes.read',
      'images.read'
  )
ON CONFLICT DO NOTHING;


-- +goose Down

DROP TABLE IF EXISTS iam.role_bindings;
DROP TABLE IF EXISTS iam.role_permissions;
DROP TABLE IF EXISTS iam.permissions;
DROP TABLE IF EXISTS iam.roles;

DROP TABLE IF EXISTS tenancy.project_memberships;
DROP TABLE IF EXISTS tenancy.projects;
DROP TABLE IF EXISTS tenancy.organization_memberships;
DROP TABLE IF EXISTS tenancy.organizations;

DROP TABLE IF EXISTS identity.users;

