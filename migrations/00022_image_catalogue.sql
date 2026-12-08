-- +goose Up

-- Organization-owned machine image metadata and immutable content versions.
-- Binary blobs are imported by the operator tooling into a content-addressed
-- file store; publication re-hashes the blob before changing its state.
-- +goose StatementBegin
DO $$
BEGIN
    IF current_user <> 'mycloud_owner' THEN
        RAISE EXCEPTION 'Migration 00022 must run as mycloud_owner (current_user=%)', current_user;
    END IF;
END;
$$;
-- +goose StatementEnd

CREATE SCHEMA IF NOT EXISTS images;
REVOKE ALL ON SCHEMA images FROM PUBLIC;
GRANT USAGE ON SCHEMA images TO mycloud_app;

INSERT INTO iam.permissions(scope_type, permission_key, description) VALUES
    ('organization', 'images.read', 'List organization machine images and published versions'),
    ('organization', 'images.manage', 'Create machine images, register versions and publish trusted images')
ON CONFLICT(scope_type, permission_key) DO NOTHING;

INSERT INTO iam.role_permissions(scope_type, role_id, permission_key)
SELECT 'organization', r.id, p.permission_key
FROM iam.roles r
JOIN iam.permissions p ON p.scope_type='organization'
WHERE r.scope_type='organization'
  AND r.role_key IN ('owner','admin','member','billing_admin','security_auditor')
  AND p.permission_key='images.read'
ON CONFLICT DO NOTHING;

INSERT INTO iam.role_permissions(scope_type, role_id, permission_key)
SELECT 'organization', r.id, p.permission_key
FROM iam.roles r
JOIN iam.permissions p ON p.scope_type='organization'
WHERE r.scope_type='organization'
  AND r.role_key IN ('owner','admin')
  AND p.permission_key='images.manage'
ON CONFLICT DO NOTHING;

CREATE TABLE images.catalog (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID NOT NULL REFERENCES tenancy.organizations(id) ON DELETE CASCADE,
    name VARCHAR(128) NOT NULL,
    slug VARCHAR(63) NOT NULL,
    description VARCHAR(1024) NOT NULL DEFAULT '',
    created_by_user_id UUID NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    CONSTRAINT uq_image_catalog_id_org UNIQUE(id, organization_id),
    CONSTRAINT uq_image_catalog_slug UNIQUE(organization_id, slug),
    CONSTRAINT ck_image_catalog_name CHECK(length(name) BETWEEN 1 AND 128 AND name !~ '[[:cntrl:]]'),
    CONSTRAINT ck_image_catalog_slug CHECK(slug ~ '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$'),
    CONSTRAINT ck_image_catalog_description CHECK(length(description)<=1024)
);
CREATE INDEX idx_image_catalog_org_name ON images.catalog(organization_id, lower(name), id);

CREATE TABLE images.versions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id UUID NOT NULL,
    image_id UUID NOT NULL,
    version VARCHAR(64) NOT NULL,
    format TEXT NOT NULL DEFAULT 'qcow2' CHECK(format='qcow2'),
    architecture TEXT NOT NULL CHECK(architecture IN ('x86_64','aarch64')),
    minimum_disk_gib BIGINT NOT NULL CHECK(minimum_disk_gib BETWEEN 1 AND 10000),
    size_bytes BIGINT NOT NULL CHECK(size_bytes BETWEEN 4 AND 214748364800),
    sha256_digest CHAR(64) NOT NULL CHECK(sha256_digest ~ '^[a-f0-9]{64}$'),
    status TEXT NOT NULL DEFAULT 'draft' CHECK(status IN ('draft','published','deprecated')),
    created_by_user_id UUID NOT NULL REFERENCES identity.users(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT statement_timestamp(),
    published_at TIMESTAMPTZ,
    deprecated_at TIMESTAMPTZ,
    CONSTRAINT fk_image_version_catalog FOREIGN KEY(image_id, organization_id)
        REFERENCES images.catalog(id, organization_id) ON DELETE CASCADE,
    CONSTRAINT uq_image_version_tag UNIQUE(image_id, version),
    CONSTRAINT uq_image_version_id_org UNIQUE(id, organization_id),
    CONSTRAINT ck_image_version_tag CHECK(version ~ '^v?(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})(-[A-Za-z0-9.-]{1,32})?$'),
    CONSTRAINT ck_image_version_publication CHECK(
        (status='draft' AND published_at IS NULL AND deprecated_at IS NULL)
        OR (status='published' AND published_at IS NOT NULL AND deprecated_at IS NULL)
        OR (status='deprecated' AND published_at IS NOT NULL AND deprecated_at IS NOT NULL)
    )
);
CREATE INDEX idx_image_versions_org_status ON images.versions(organization_id, status, created_at DESC);
CREATE INDEX idx_image_versions_image_tag ON images.versions(image_id, created_at DESC);
CREATE INDEX idx_image_versions_digest ON images.versions(sha256_digest);

-- Once published, binary identity and launch requirements are immutable.
-- The only supported subsequent transition is published -> deprecated.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION images.guard_version_mutation()
RETURNS TRIGGER
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path=pg_catalog
AS $$
BEGIN
    IF NEW.organization_id IS DISTINCT FROM OLD.organization_id
       OR NEW.image_id IS DISTINCT FROM OLD.image_id
       OR NEW.version IS DISTINCT FROM OLD.version
       OR NEW.format IS DISTINCT FROM OLD.format
       OR NEW.architecture IS DISTINCT FROM OLD.architecture
       OR NEW.minimum_disk_gib IS DISTINCT FROM OLD.minimum_disk_gib
       OR NEW.size_bytes IS DISTINCT FROM OLD.size_bytes
       OR NEW.sha256_digest IS DISTINCT FROM OLD.sha256_digest
       OR NEW.created_by_user_id IS DISTINCT FROM OLD.created_by_user_id THEN
        RAISE EXCEPTION 'image version identity and content metadata are immutable' USING ERRCODE='42501';
    END IF;
    IF OLD.status='draft' AND NEW.status NOT IN ('draft','published') THEN
        RAISE EXCEPTION 'invalid image version state transition' USING ERRCODE='P0001';
    END IF;
    IF OLD.status='published' AND NEW.status NOT IN ('published','deprecated') THEN
        RAISE EXCEPTION 'published image versions cannot be unpublished' USING ERRCODE='P0001';
    END IF;
    IF OLD.status='deprecated' AND NEW.status IS DISTINCT FROM OLD.status THEN
        RAISE EXCEPTION 'deprecated image versions are immutable' USING ERRCODE='P0001';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION images.guard_version_mutation() FROM PUBLIC;
CREATE TRIGGER trg_image_version_immutable
BEFORE UPDATE ON images.versions
FOR EACH ROW EXECUTE FUNCTION images.guard_version_mutation();

-- Fixed-purpose organization checks. These functions are owned by
-- mycloud_owner and invoke the low-level RLS helper only through that owner.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_read_images(target_organization_id UUID)
RETURNS BOOLEAN
LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog
AS $$
    SELECT target_organization_id=app_private.current_organization_id()
       AND (app_private.has_organization_permission(target_organization_id,'images.read')
         OR app_private.has_organization_permission(target_organization_id,'images.manage'));
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION app_private.can_manage_images(target_organization_id UUID)
RETURNS BOOLEAN
LANGUAGE sql STABLE SECURITY DEFINER SET search_path=pg_catalog
AS $$
    SELECT target_organization_id=app_private.current_organization_id()
       AND app_private.has_organization_permission(target_organization_id,'images.manage');
$$;
-- +goose StatementEnd

REVOKE ALL ON FUNCTION app_private.can_read_images(UUID) FROM PUBLIC;
REVOKE ALL ON FUNCTION app_private.can_manage_images(UUID) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION app_private.can_read_images(UUID) TO mycloud_app;
GRANT EXECUTE ON FUNCTION app_private.can_manage_images(UUID) TO mycloud_app;

ALTER TABLE images.catalog ENABLE ROW LEVEL SECURITY;
ALTER TABLE images.catalog FORCE ROW LEVEL SECURITY;
CREATE POLICY images_catalog_owner ON images.catalog FOR ALL TO mycloud_owner USING(TRUE) WITH CHECK(TRUE);
CREATE POLICY images_catalog_select ON images.catalog FOR SELECT TO mycloud_app
    USING(app_private.can_read_images(organization_id));
CREATE POLICY images_catalog_insert ON images.catalog FOR INSERT TO mycloud_app
    WITH CHECK(organization_id=app_private.current_organization_id()
      AND created_by_user_id=app_private.current_user_id()
      AND app_private.can_manage_images(organization_id));

ALTER TABLE images.versions ENABLE ROW LEVEL SECURITY;
ALTER TABLE images.versions FORCE ROW LEVEL SECURITY;
CREATE POLICY image_versions_owner ON images.versions FOR ALL TO mycloud_owner USING(TRUE) WITH CHECK(TRUE);
CREATE POLICY image_versions_select ON images.versions FOR SELECT TO mycloud_app
    USING(app_private.can_read_images(organization_id));
CREATE POLICY image_versions_insert ON images.versions FOR INSERT TO mycloud_app
    WITH CHECK(organization_id=app_private.current_organization_id()
      AND created_by_user_id=app_private.current_user_id()
      AND status='draft'
      AND app_private.can_manage_images(organization_id));
CREATE POLICY image_versions_update ON images.versions FOR UPDATE TO mycloud_app
    USING(app_private.can_manage_images(organization_id))
    WITH CHECK(app_private.can_manage_images(organization_id));

REVOKE ALL ON images.catalog, images.versions FROM PUBLIC, mycloud_app, mycloud_worker, mycloud_quota_worker;
GRANT SELECT ON images.catalog, images.versions TO mycloud_app;
GRANT INSERT(organization_id,name,slug,description,created_by_user_id)
    ON images.catalog TO mycloud_app;
GRANT INSERT(organization_id,image_id,version,format,architecture,minimum_disk_gib,size_bytes,sha256_digest,created_by_user_id)
    ON images.versions TO mycloud_app;
GRANT UPDATE(status,published_at,deprecated_at) ON images.versions TO mycloud_app;

-- Keep image events in the same immutable organization audit stream.
ALTER TABLE audit.events DROP CONSTRAINT IF EXISTS events_action_check;
ALTER TABLE audit.events ADD CONSTRAINT events_action_check CHECK(action IN (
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
    'iam.policy.detached',
    'image.created',
    'image.version.registered',
    'image.version.published',
    'image.version.deprecated'
));

DROP POLICY IF EXISTS audit_events_tenant_insert ON audit.events;
CREATE POLICY audit_events_tenant_insert ON audit.events
    FOR INSERT TO mycloud_app
    WITH CHECK (
        (app_private.current_organization_id() IS NULL
            OR organization_id=app_private.current_organization_id())
        AND actor_user_id=app_private.current_user_id()
        AND (
            app_private.can_manage_organization(organization_id)
            OR (
                action LIKE 'project.member.%'
                AND COALESCE(metadata->>'project_id','') ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
                AND (
                    app_private.can_manage_project_members(organization_id,(metadata->>'project_id')::uuid)
                    OR app_private.can_manage_project_role_bindings(organization_id,(metadata->>'project_id')::uuid)
                )
            )
            OR (
                action='organization.invitation.accepted'
                AND target_user_id=app_private.current_user_id()
                AND app_private.can_accept_invitation(organization_id,target_user_id)
            )
            OR (action LIKE 'iam.policy.%' AND app_private.can_manage_iam_policies(organization_id))
            OR (action LIKE 'image.%' AND app_private.can_manage_images(organization_id))
        )
    );

COMMENT ON TABLE images.catalog IS 'Organization-owned machine image catalogue. Image binaries live in the content-addressed image store.';
COMMENT ON TABLE images.versions IS 'Immutable QCOW2 image versions identified by SHA-256 digest. Published versions can only be deprecated.';
COMMENT ON FUNCTION app_private.can_read_images(UUID) IS 'Fixed-purpose organization-scoped image read predicate.';
COMMENT ON FUNCTION app_private.can_manage_images(UUID) IS 'Fixed-purpose organization-scoped image management predicate.';

-- +goose Down
-- Audit history is retained. Image action values remain allowed by the audit
-- check constraint so that existing immutable events are never invalidated.
DROP POLICY IF EXISTS images_catalog_select ON images.catalog;
DROP POLICY IF EXISTS images_catalog_insert ON images.catalog;
DROP POLICY IF EXISTS images_catalog_owner ON images.catalog;
DROP POLICY IF EXISTS image_versions_select ON images.versions;
DROP POLICY IF EXISTS image_versions_insert ON images.versions;
DROP POLICY IF EXISTS image_versions_update ON images.versions;
DROP POLICY IF EXISTS image_versions_owner ON images.versions;
DROP POLICY IF EXISTS audit_events_tenant_insert ON audit.events;
DROP TRIGGER IF EXISTS trg_image_version_immutable ON images.versions;
DROP TABLE IF EXISTS images.versions;
DROP TABLE IF EXISTS images.catalog;
DROP FUNCTION IF EXISTS images.guard_version_mutation();
DROP FUNCTION IF EXISTS app_private.can_read_images(UUID);
DROP FUNCTION IF EXISTS app_private.can_manage_images(UUID);
DROP SCHEMA IF EXISTS images;

-- Restore the audit insert policy from the previous migration. Keep image
-- permission catalogue entries and audit action values because custom policy
-- documents and historical events may already refer to them.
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
