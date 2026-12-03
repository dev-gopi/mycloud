-- +goose Up

-- Listing organization members is distinct from mutating memberships.
-- Keep this permission restricted to organization owners and administrators.
INSERT INTO iam.permissions (scope_type, permission_key, description)
VALUES ('organization', 'organizations.members.read', 'List organization members')
ON CONFLICT (scope_type, permission_key) DO NOTHING;

INSERT INTO iam.role_permissions (scope_type, role_id, permission_key)
SELECT 'organization', r.id, 'organizations.members.read'
FROM iam.roles r
WHERE r.scope_type = 'organization'
  AND r.role_key IN ('owner', 'admin')
ON CONFLICT DO NOTHING;

-- +goose Down
DELETE FROM iam.role_permissions
WHERE scope_type = 'organization'
  AND permission_key = 'organizations.members.read';

DELETE FROM iam.permissions
WHERE scope_type = 'organization'
  AND permission_key = 'organizations.members.read';
