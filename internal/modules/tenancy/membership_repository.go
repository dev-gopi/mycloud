package tenancy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
)

// ListOrganizationMembers returns a stable UUID-keyset page. Only active
// organization owners/admins can list member details in this implementation.
func (r *Repository) ListOrganizationMembers(ctx context.Context, actorUserID, organizationID string, pageSize int, pageToken string) (Page[OrganizationMember], error) {
	if r == nil || r.db == nil {
		return Page[OrganizationMember]{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) {
		return Page[OrganizationMember]{}, ErrInvalidInput
	}
	size, cursor, err := normalizePage(pageSize, pageToken)
	if err != nil {
		return Page[OrganizationMember]{}, err
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return Page[OrganizationMember]{}, fmt.Errorf("begin organization member list: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := lockInvitationManagerRoles(ctx, tx, actorUserID, organizationID); err != nil {
		return Page[OrganizationMember]{}, err
	}

	rows, err := tx.Query(ctx, `
SELECT u.id::text,
       COALESCE(u.email, ''),
       COALESCE(u.display_name, ''),
       m.status,
       (o.created_by_user_id = m.user_id) AS is_root_user,
       COALESCE(m.joined_at, m.created_at),
       m.created_at,
       COALESCE(
           array_agg(DISTINCT r.role_key) FILTER (WHERE r.role_key IS NOT NULL),
           ARRAY[]::text[]
       )
FROM tenancy.organization_memberships m
JOIN identity.users u ON u.id = m.user_id
JOIN tenancy.organizations o ON o.id = m.organization_id
LEFT JOIN iam.role_bindings rb
  ON rb.organization_id = m.organization_id
 AND rb.user_id = m.user_id
 AND rb.scope_type = 'organization'
 AND rb.project_id IS NULL
LEFT JOIN iam.roles r ON r.id = rb.role_id AND r.scope_type = 'organization'
WHERE m.organization_id = $1::uuid
  AND ($2::uuid IS NULL OR m.user_id > $2::uuid)
GROUP BY u.id, u.email, u.display_name, m.status, o.created_by_user_id, m.joined_at, m.created_at
ORDER BY u.id
LIMIT $3
`, organizationID, nullableString(cursor), size+1)
	if err != nil {
		return Page[OrganizationMember]{}, fmt.Errorf("query organization members: %w", err)
	}
	defer rows.Close()

	items := make([]OrganizationMember, 0, size+1)
	for rows.Next() {
		var member OrganizationMember
		if err := rows.Scan(&member.UserID, &member.Email, &member.DisplayName, &member.Status, &member.IsRootUser, &member.JoinedAt, &member.CreatedAt, &member.Roles); err != nil {
			return Page[OrganizationMember]{}, fmt.Errorf("scan organization member: %w", err)
		}
		sort.Strings(member.Roles)
		items = append(items, member)
	}
	if err := rows.Err(); err != nil {
		return Page[OrganizationMember]{}, fmt.Errorf("iterate organization members: %w", err)
	}
	rows.Close()
	if err := tx.Commit(ctx); err != nil {
		return Page[OrganizationMember]{}, fmt.Errorf("commit organization member list: %w", err)
	}
	return makePage(items, size), nil
}

// ChangeOrganizationMemberRole replaces the target's organization-scoped role
// binding in one transaction. Owner bindings are immutable here; ownership
// transfer is a separate, audited workflow that will be designed later.
func (r *Repository) ChangeOrganizationMemberRole(ctx context.Context, actorUserID, organizationID, memberUserID, roleKey string) (OrganizationMember, error) {
	if r == nil || r.db == nil {
		return OrganizationMember{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) || !IsUUID(memberUserID) {
		return OrganizationMember{}, ErrInvalidInput
	}
	roleKey = strings.ToLower(strings.TrimSpace(roleKey))
	if roleKey != "admin" && roleKey != "member" && roleKey != "billing_admin" && roleKey != "security_auditor" {
		return OrganizationMember{}, ErrInvalidInput
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return OrganizationMember{}, fmt.Errorf("begin organization member role transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actorRoles, err := lockInvitationManagerRoles(ctx, tx, actorUserID, organizationID)
	if err != nil {
		return OrganizationMember{}, err
	}
	if !canGrantInvitationRole(actorRoles, roleKey) {
		return OrganizationMember{}, ErrForbidden
	}
	status, targetRoles, err := lockOrganizationMember(ctx, tx, organizationID, memberUserID)
	if err != nil {
		return OrganizationMember{}, err
	}
	if containsRole(targetRoles, "owner") {
		return OrganizationMember{}, ErrConflict
	}
	_, actorIsOwner := actorRoles["owner"]
	if _, actorIsAdmin := actorRoles["admin"]; actorIsAdmin && !actorIsOwner && containsRole(targetRoles, "admin") {
		return OrganizationMember{}, ErrForbidden
	}
	if status != "active" && status != "suspended" {
		return OrganizationMember{}, ErrConflict
	}
	if len(targetRoles) == 1 && targetRoles[0] == roleKey {
		member, err := getOrganizationMemberTx(ctx, tx, organizationID, memberUserID)
		if err != nil {
			return OrganizationMember{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return OrganizationMember{}, fmt.Errorf("commit unchanged organization role: %w", err)
		}
		return member, nil
	}

	if _, err := tx.Exec(ctx, `
DELETE FROM iam.role_bindings
WHERE organization_id = $1::uuid
  AND user_id = $2::uuid
  AND scope_type = 'organization'
  AND project_id IS NULL
`, organizationID, memberUserID); err != nil {
		return OrganizationMember{}, fmt.Errorf("remove previous organization role: %w", err)
	}
	result, err := tx.Exec(ctx, `
INSERT INTO iam.role_bindings (
    organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id
)
SELECT $1::uuid, NULL, $2::uuid, 'organization', r.id, $3::uuid
FROM iam.roles r
WHERE r.scope_type = 'organization' AND r.role_key = $4
`, organizationID, memberUserID, actorUserID, roleKey)
	if err != nil {
		return OrganizationMember{}, fmt.Errorf("grant new organization role: %w", err)
	}
	if result.RowsAffected() != 1 {
		return OrganizationMember{}, errors.New("requested organization system role does not exist")
	}
	if err := insertMembershipAuditEvent(ctx, tx, actorUserID, organizationID, memberUserID,
		"organization.member.role_changed", map[string]any{
			"previous_roles": targetRoles,
			"new_role":       roleKey,
		}); err != nil {
		return OrganizationMember{}, fmt.Errorf("write organization membership audit event: %w", err)
	}
	member, err := getOrganizationMemberTx(ctx, tx, organizationID, memberUserID)
	if err != nil {
		return OrganizationMember{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return OrganizationMember{}, fmt.Errorf("commit organization role change: %w", err)
	}
	return member, nil
}

// SetOrganizationMemberStatus supports only active transitions: suspend,
// reactivate, and remove. Removed members must rejoin through a fresh invitation.
func (r *Repository) SetOrganizationMemberStatus(ctx context.Context, actorUserID, organizationID, memberUserID, targetStatus string) (OrganizationMember, error) {
	if r == nil || r.db == nil {
		return OrganizationMember{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) || !IsUUID(memberUserID) {
		return OrganizationMember{}, ErrInvalidInput
	}
	if targetStatus != "suspended" && targetStatus != "active" && targetStatus != "removed" {
		return OrganizationMember{}, ErrInvalidInput
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return OrganizationMember{}, fmt.Errorf("begin organization member status transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	actorRoles, err := lockInvitationManagerRoles(ctx, tx, actorUserID, organizationID)
	if err != nil {
		return OrganizationMember{}, err
	}
	currentStatus, targetRoles, err := lockOrganizationMember(ctx, tx, organizationID, memberUserID)
	if err != nil {
		return OrganizationMember{}, err
	}
	if containsRole(targetRoles, "owner") {
		return OrganizationMember{}, ErrConflict
	}
	_, actorIsOwner := actorRoles["owner"]
	if _, actorIsAdmin := actorRoles["admin"]; actorIsAdmin && !actorIsOwner && containsRole(targetRoles, "admin") {
		return OrganizationMember{}, ErrForbidden
	}

	changed := false
	switch targetStatus {
	case "suspended":
		if currentStatus == "removed" || currentStatus == "pending" {
			return OrganizationMember{}, ErrConflict
		}
		if currentStatus == "active" {
			if _, err := tx.Exec(ctx, `
UPDATE tenancy.organization_memberships
SET status = 'suspended', updated_at = NOW()
WHERE organization_id = $1::uuid AND user_id = $2::uuid AND status = 'active'
`, organizationID, memberUserID); err != nil {
				return OrganizationMember{}, fmt.Errorf("suspend organization membership: %w", err)
			}
			changed = true
		}
	case "active":
		if currentStatus == "removed" || currentStatus == "pending" {
			return OrganizationMember{}, ErrConflict
		}
		if currentStatus == "suspended" {
			if _, err := tx.Exec(ctx, `
UPDATE tenancy.organization_memberships
SET status = 'active', updated_at = NOW()
WHERE organization_id = $1::uuid AND user_id = $2::uuid AND status = 'suspended'
`, organizationID, memberUserID); err != nil {
				return OrganizationMember{}, fmt.Errorf("reactivate organization membership: %w", err)
			}
			changed = true
		}
	case "removed":
		if currentStatus != "removed" {
			// Remove all role bindings before changing project memberships because
			// role_bindings reference both organization and project memberships.
			if _, err := tx.Exec(ctx, `
DELETE FROM iam.role_bindings
WHERE organization_id = $1::uuid AND user_id = $2::uuid
`, organizationID, memberUserID); err != nil {
				return OrganizationMember{}, fmt.Errorf("remove organization and project role bindings: %w", err)
			}
			if _, err := tx.Exec(ctx, `
UPDATE tenancy.project_memberships
SET status = 'removed', updated_at = NOW()
WHERE organization_id = $1::uuid AND user_id = $2::uuid
  AND status <> 'removed'
`, organizationID, memberUserID); err != nil {
				return OrganizationMember{}, fmt.Errorf("remove project memberships: %w", err)
			}
			if _, err := tx.Exec(ctx, `
UPDATE tenancy.organization_memberships
SET status = 'removed', updated_at = NOW()
WHERE organization_id = $1::uuid AND user_id = $2::uuid
  AND status IN ('active', 'suspended', 'pending')
`, organizationID, memberUserID); err != nil {
				return OrganizationMember{}, fmt.Errorf("remove organization membership: %w", err)
			}
			changed = true
		}
	}

	if changed {
		action := map[string]string{
			"suspended": "organization.member.suspended",
			"active":    "organization.member.reactivated",
			"removed":   "organization.member.removed",
		}[targetStatus]
		if err := insertMembershipAuditEvent(ctx, tx, actorUserID, organizationID, memberUserID, action, map[string]any{
			"previous_status": currentStatus,
			"new_status":      targetStatus,
		}); err != nil {
			return OrganizationMember{}, fmt.Errorf("write organization membership audit event: %w", err)
		}
	}

	member, err := getOrganizationMemberTx(ctx, tx, organizationID, memberUserID)
	if err != nil {
		return OrganizationMember{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return OrganizationMember{}, fmt.Errorf("commit organization member status change: %w", err)
	}
	return member, nil
}

func lockOrganizationMember(ctx context.Context, tx pgx.Tx, organizationID, memberUserID string) (string, []string, error) {
	var status string
	err := tx.QueryRow(ctx, `
SELECT m.status
FROM tenancy.organization_memberships m
JOIN tenancy.organizations o ON o.id = m.organization_id
WHERE m.organization_id = $1::uuid
  AND m.user_id = $2::uuid
  AND o.status = 'active'
FOR UPDATE OF m
`, organizationID, memberUserID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, ErrNotFound
	}
	if err != nil {
		return "", nil, fmt.Errorf("lock organization membership: %w", err)
	}
	rows, err := tx.Query(ctx, `
SELECT r.role_key
FROM iam.role_bindings rb
JOIN iam.roles r ON r.id = rb.role_id
WHERE rb.organization_id = $1::uuid
  AND rb.user_id = $2::uuid
  AND rb.scope_type = 'organization'
  AND rb.project_id IS NULL
ORDER BY r.role_key
`, organizationID, memberUserID)
	if err != nil {
		return "", nil, fmt.Errorf("load target organization roles: %w", err)
	}
	defer rows.Close()
	roles := make([]string, 0, 2)
	for rows.Next() {
		var role string
		if err := rows.Scan(&role); err != nil {
			return "", nil, fmt.Errorf("scan target organization role: %w", err)
		}
		roles = append(roles, role)
	}
	if err := rows.Err(); err != nil {
		return "", nil, fmt.Errorf("iterate target organization roles: %w", err)
	}
	rows.Close()
	// Protect the original creator even if a historical/manual data repair
	// accidentally removed their owner role binding.
	var creatorID string
	if err := tx.QueryRow(ctx, `SELECT created_by_user_id::text FROM tenancy.organizations WHERE id = $1::uuid`, organizationID).Scan(&creatorID); err != nil {
		return "", nil, fmt.Errorf("load organization creator: %w", err)
	}
	if creatorID == memberUserID && !containsRole(roles, "owner") {
		roles = append(roles, "owner")
	}
	return status, roles, nil
}

func getOrganizationMemberTx(ctx context.Context, tx pgx.Tx, organizationID, memberUserID string) (OrganizationMember, error) {
	var member OrganizationMember
	err := tx.QueryRow(ctx, `
SELECT u.id::text,
       COALESCE(u.email, ''),
       COALESCE(u.display_name, ''),
       m.status,
       (o.created_by_user_id = m.user_id) AS is_root_user,
       COALESCE(m.joined_at, m.created_at),
       m.created_at,
       COALESCE(
           array_agg(DISTINCT r.role_key) FILTER (WHERE r.role_key IS NOT NULL),
           ARRAY[]::text[]
       )
FROM tenancy.organization_memberships m
JOIN identity.users u ON u.id = m.user_id
JOIN tenancy.organizations o ON o.id = m.organization_id
LEFT JOIN iam.role_bindings rb
  ON rb.organization_id = m.organization_id
 AND rb.user_id = m.user_id
 AND rb.scope_type = 'organization'
 AND rb.project_id IS NULL
LEFT JOIN iam.roles r ON r.id = rb.role_id AND r.scope_type = 'organization'
WHERE m.organization_id = $1::uuid AND m.user_id = $2::uuid
GROUP BY u.id, u.email, u.display_name, m.status, o.created_by_user_id, m.joined_at, m.created_at
`, organizationID, memberUserID).Scan(
		&member.UserID, &member.Email, &member.DisplayName, &member.Status,
		&member.IsRootUser, &member.JoinedAt, &member.CreatedAt, &member.Roles,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return OrganizationMember{}, ErrNotFound
	}
	if err != nil {
		return OrganizationMember{}, fmt.Errorf("read organization member: %w", err)
	}
	sort.Strings(member.Roles)
	if member.Roles == nil {
		member.Roles = []string{}
	}
	return member, nil
}

func containsRole(roles []string, expected string) bool {
	for _, role := range roles {
		if role == expected {
			return true
		}
	}
	return false
}

func insertMembershipAuditEvent(ctx context.Context, tx pgx.Tx, actorUserID, organizationID, targetUserID, action string, metadata map[string]any) error {
	payload, err := json.Marshal(metadata)
	if err != nil {
		return fmt.Errorf("marshal membership audit metadata: %w", err)
	}
	_, err = tx.Exec(ctx, `
INSERT INTO audit.events (organization_id, actor_user_id, target_user_id, action, metadata)
VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5::jsonb)
`, organizationID, actorUserID, targetUserID, action, string(payload))
	if err != nil {
		return fmt.Errorf("insert append-only membership audit event: %w", err)
	}
	return nil
}
