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

// ListProjectMembers returns a stable UUID-keyset page. Only project member
// managers or organization member managers can inspect the full member list.
func (r *Repository) ListProjectMembers(ctx context.Context, actorUserID, organizationID, projectID string, pageSize int, pageToken string) (Page[ProjectMember], error) {
	if r == nil || r.db == nil {
		return Page[ProjectMember]{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) || !IsUUID(projectID) {
		return Page[ProjectMember]{}, ErrInvalidInput
	}
	size, cursor, err := normalizePage(pageSize, pageToken)
	if err != nil {
		return Page[ProjectMember]{}, err
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return Page[ProjectMember]{}, fmt.Errorf("begin project member list: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := authorizeProjectMembershipTx(ctx, tx, actorUserID, organizationID, projectID, "projects.members.manage", "organizations.members.manage"); err != nil {
		return Page[ProjectMember]{}, err
	}

	rows, err := tx.Query(ctx, `
SELECT u.id::text,
       COALESCE(u.email, ''),
       COALESCE(u.display_name, ''),
       pm.status,
       (pr.created_by_user_id = pm.user_id) AS is_project_creator,
       pm.joined_at,
       pm.created_at,
       COALESCE(
           array_agg(DISTINCT r.role_key) FILTER (WHERE r.role_key IS NOT NULL),
           ARRAY[]::text[]
       )
FROM tenancy.project_memberships pm
JOIN identity.users u ON u.id = pm.user_id
JOIN tenancy.projects pr ON pr.organization_id = pm.organization_id AND pr.id = pm.project_id
LEFT JOIN iam.role_bindings rb
  ON rb.organization_id = pm.organization_id
 AND rb.project_id = pm.project_id
 AND rb.user_id = pm.user_id
 AND rb.scope_type = 'project'
LEFT JOIN iam.roles r ON r.id = rb.role_id AND r.scope_type = 'project'
WHERE pm.organization_id = $1::uuid
  AND pm.project_id = $2::uuid
  AND ($3::uuid IS NULL OR pm.user_id > $3::uuid)
GROUP BY u.id, u.email, u.display_name, pm.status, pr.created_by_user_id, pm.joined_at, pm.created_at
ORDER BY u.id
LIMIT $4
`, organizationID, projectID, nullableString(cursor), size+1)
	if err != nil {
		return Page[ProjectMember]{}, fmt.Errorf("query project members: %w", err)
	}
	defer rows.Close()
	items := make([]ProjectMember, 0, size+1)
	for rows.Next() {
		var member ProjectMember
		if err := rows.Scan(&member.UserID, &member.Email, &member.DisplayName, &member.Status, &member.IsProjectCreator, &member.JoinedAt, &member.CreatedAt, &member.Roles); err != nil {
			return Page[ProjectMember]{}, fmt.Errorf("scan project member: %w", err)
		}
		sort.Strings(member.Roles)
		if member.Roles == nil {
			member.Roles = []string{}
		}
		items = append(items, member)
	}
	if err := rows.Err(); err != nil {
		return Page[ProjectMember]{}, fmt.Errorf("iterate project members: %w", err)
	}
	rows.Close()
	if err := tx.Commit(ctx); err != nil {
		return Page[ProjectMember]{}, fmt.Errorf("commit project member list: %w", err)
	}
	return makePage(items, size), nil
}

// AddProjectMember activates a new/rejoined project membership and grants one
// project role atomically. The target must already be an active organization
// member; project invitations are intentionally not implicit org invitations.
func (r *Repository) AddProjectMember(ctx context.Context, actorUserID, organizationID, projectID, memberUserID, roleKey string) (ProjectMember, error) {
	if r == nil || r.db == nil {
		return ProjectMember{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) || !IsUUID(projectID) || !IsUUID(memberUserID) || !validProjectRole(roleKey) {
		return ProjectMember{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return ProjectMember{}, fmt.Errorf("begin project member add: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	creatorID, err := lockProjectForIAMChange(ctx, tx, organizationID, projectID)
	if err != nil {
		return ProjectMember{}, err
	}
	if err := authorizeProjectMembershipTx(ctx, tx, actorUserID, organizationID, projectID, "projects.members.manage", "organizations.members.manage"); err != nil {
		return ProjectMember{}, err
	}
	if err := authorizeProjectMembershipTx(ctx, tx, actorUserID, organizationID, projectID, "iam.role_bindings.manage", "iam.role_bindings.manage"); err != nil {
		return ProjectMember{}, err
	}
	if strings.EqualFold(creatorID, memberUserID) && roleKey != "admin" {
		return ProjectMember{}, ErrConflict
	}

	var activeOrganizationMember bool
	if err := tx.QueryRow(ctx, `
SELECT app_private.is_active_organization_member_for_project($1::uuid, $2::uuid, $3::uuid)
`, organizationID, projectID, memberUserID).Scan(&activeOrganizationMember); err != nil {
		return ProjectMember{}, fmt.Errorf("validate target organization membership: %w", err)
	}
	if !activeOrganizationMember {
		return ProjectMember{}, ErrNotFound
	}

	var previousStatus string
	err = tx.QueryRow(ctx, `
SELECT status
FROM tenancy.project_memberships
WHERE organization_id = $1::uuid AND project_id = $2::uuid AND user_id = $3::uuid
FOR UPDATE
`, organizationID, projectID, memberUserID).Scan(&previousStatus)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if _, err := tx.Exec(ctx, `
INSERT INTO tenancy.project_memberships (organization_id, project_id, user_id, status)
VALUES ($1::uuid, $2::uuid, $3::uuid, 'active')
`, organizationID, projectID, memberUserID); err != nil {
			return ProjectMember{}, translateDatabaseError("add project member", err)
		}
		previousStatus = "not_member"
	case err != nil:
		return ProjectMember{}, fmt.Errorf("lock existing project membership: %w", err)
	case previousStatus == "active":
		return ProjectMember{}, ErrConflict
	case previousStatus == "suspended":
		return ProjectMember{}, ErrConflict
	case previousStatus == "removed":
		if _, err := tx.Exec(ctx, `
UPDATE tenancy.project_memberships
SET status = 'active', joined_at = NOW(), updated_at = NOW()
WHERE organization_id = $1::uuid AND project_id = $2::uuid AND user_id = $3::uuid AND status = 'removed'
`, organizationID, projectID, memberUserID); err != nil {
			return ProjectMember{}, fmt.Errorf("reactivate removed project membership: %w", err)
		}
	default:
		return ProjectMember{}, ErrConflict
	}

	if err := replaceProjectRoleTx(ctx, tx, actorUserID, organizationID, projectID, memberUserID, roleKey); err != nil {
		return ProjectMember{}, err
	}
	if err := insertProjectMembershipAuditEvent(ctx, tx, actorUserID, organizationID, memberUserID, "project.member.added", map[string]any{
		"project_id": projectID, "previous_status": previousStatus, "new_status": "active", "role": roleKey,
	}); err != nil {
		return ProjectMember{}, err
	}
	member, err := getProjectMemberTx(ctx, tx, organizationID, projectID, memberUserID)
	if err != nil {
		return ProjectMember{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ProjectMember{}, fmt.Errorf("commit project member add: %w", err)
	}
	return member, nil
}

// ChangeProjectMemberRole replaces the member's project role in one
// transaction. The project creator and last active project administrator
// cannot be demoted, preventing accidental project lockout.
func (r *Repository) ChangeProjectMemberRole(ctx context.Context, actorUserID, organizationID, projectID, memberUserID, roleKey string) (ProjectMember, error) {
	if r == nil || r.db == nil {
		return ProjectMember{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) || !IsUUID(projectID) || !IsUUID(memberUserID) || !validProjectRole(roleKey) {
		return ProjectMember{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return ProjectMember{}, fmt.Errorf("begin project role change: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	creatorID, err := lockProjectForIAMChange(ctx, tx, organizationID, projectID)
	if err != nil {
		return ProjectMember{}, err
	}
	if err := authorizeProjectMembershipTx(ctx, tx, actorUserID, organizationID, projectID, "iam.role_bindings.manage", "iam.role_bindings.manage"); err != nil {
		return ProjectMember{}, err
	}
	status, currentRoles, err := lockProjectMember(ctx, tx, organizationID, projectID, memberUserID)
	if err != nil {
		return ProjectMember{}, err
	}
	if status != "active" {
		return ProjectMember{}, ErrConflict
	}
	if strings.EqualFold(creatorID, memberUserID) && roleKey != "admin" {
		return ProjectMember{}, ErrConflict
	}
	if containsRole(currentRoles, "admin") && roleKey != "admin" {
		if err := ensureAnotherActiveProjectAdmin(ctx, tx, organizationID, projectID, memberUserID); err != nil {
			return ProjectMember{}, err
		}
	}
	if len(currentRoles) == 1 && currentRoles[0] == roleKey {
		member, err := getProjectMemberTx(ctx, tx, organizationID, projectID, memberUserID)
		if err != nil {
			return ProjectMember{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return ProjectMember{}, fmt.Errorf("commit unchanged project role: %w", err)
		}
		return member, nil
	}
	if err := replaceProjectRoleTx(ctx, tx, actorUserID, organizationID, projectID, memberUserID, roleKey); err != nil {
		return ProjectMember{}, err
	}
	if err := insertProjectMembershipAuditEvent(ctx, tx, actorUserID, organizationID, memberUserID, "project.member.role_changed", map[string]any{
		"project_id": projectID, "previous_roles": currentRoles, "new_role": roleKey,
	}); err != nil {
		return ProjectMember{}, err
	}
	member, err := getProjectMemberTx(ctx, tx, organizationID, projectID, memberUserID)
	if err != nil {
		return ProjectMember{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ProjectMember{}, fmt.Errorf("commit project role change: %w", err)
	}
	return member, nil
}

// SetProjectMemberStatus supports suspend, reactivate and soft removal. Role
// bindings survive suspension for safe reactivation; removal deletes bindings.
func (r *Repository) SetProjectMemberStatus(ctx context.Context, actorUserID, organizationID, projectID, memberUserID, targetStatus string) (ProjectMember, error) {
	if r == nil || r.db == nil {
		return ProjectMember{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) || !IsUUID(projectID) || !IsUUID(memberUserID) {
		return ProjectMember{}, ErrInvalidInput
	}
	if targetStatus != "suspended" && targetStatus != "active" && targetStatus != "removed" {
		return ProjectMember{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return ProjectMember{}, fmt.Errorf("begin project member status change: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	creatorID, err := lockProjectForIAMChange(ctx, tx, organizationID, projectID)
	if err != nil {
		return ProjectMember{}, err
	}
	if err := authorizeProjectMembershipTx(ctx, tx, actorUserID, organizationID, projectID, "projects.members.manage", "organizations.members.manage"); err != nil {
		return ProjectMember{}, err
	}
	status, roles, err := lockProjectMember(ctx, tx, organizationID, projectID, memberUserID)
	if err != nil {
		return ProjectMember{}, err
	}
	if status == "removed" && targetStatus != "active" {
		member, err := getProjectMemberTx(ctx, tx, organizationID, projectID, memberUserID)
		if err != nil {
			return ProjectMember{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return ProjectMember{}, fmt.Errorf("commit unchanged removed project member: %w", err)
		}
		return member, nil
	}
	if targetStatus == "active" {
		if status != "suspended" {
			return ProjectMember{}, ErrConflict
		}
		var activeOrganizationMember bool
		if err := tx.QueryRow(ctx, `
SELECT app_private.is_active_organization_member_for_project($1::uuid, $2::uuid, $3::uuid)
`, organizationID, projectID, memberUserID).Scan(&activeOrganizationMember); err != nil {
			return ProjectMember{}, fmt.Errorf("validate target organization membership before reactivation: %w", err)
		}
		if !activeOrganizationMember {
			return ProjectMember{}, ErrConflict
		}
	}
	if (targetStatus == "suspended" || targetStatus == "removed") && strings.EqualFold(creatorID, memberUserID) {
		return ProjectMember{}, ErrConflict
	}
	if (targetStatus == "suspended" || targetStatus == "removed") && status == "active" && containsRole(roles, "admin") {
		if err := ensureAnotherActiveProjectAdmin(ctx, tx, organizationID, projectID, memberUserID); err != nil {
			return ProjectMember{}, err
		}
	}
	if targetStatus == "removed" {
		if err := authorizeProjectMembershipTx(ctx, tx, actorUserID, organizationID, projectID, "iam.role_bindings.manage", "iam.role_bindings.manage"); err != nil {
			return ProjectMember{}, err
		}
		if _, err := tx.Exec(ctx, `
DELETE FROM iam.role_bindings
WHERE organization_id = $1::uuid AND project_id = $2::uuid AND user_id = $3::uuid AND scope_type = 'project'
`, organizationID, projectID, memberUserID); err != nil {
			return ProjectMember{}, fmt.Errorf("remove project role bindings: %w", err)
		}
	}
	if status != targetStatus {
		if _, err := tx.Exec(ctx, `
UPDATE tenancy.project_memberships
SET status = $4, updated_at = NOW()
WHERE organization_id = $1::uuid AND project_id = $2::uuid AND user_id = $3::uuid
`, organizationID, projectID, memberUserID, targetStatus); err != nil {
			return ProjectMember{}, fmt.Errorf("update project membership status: %w", err)
		}
		action := map[string]string{
			"suspended": "project.member.suspended",
			"active":    "project.member.reactivated",
			"removed":   "project.member.removed",
		}[targetStatus]
		if err := insertProjectMembershipAuditEvent(ctx, tx, actorUserID, organizationID, memberUserID, action, map[string]any{
			"project_id": projectID, "previous_status": status, "new_status": targetStatus,
		}); err != nil {
			return ProjectMember{}, err
		}
	}
	member, err := getProjectMemberTx(ctx, tx, organizationID, projectID, memberUserID)
	if err != nil {
		return ProjectMember{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return ProjectMember{}, fmt.Errorf("commit project member status change: %w", err)
	}
	return member, nil
}

// authorizeProjectMembershipTx verifies both active tenant context and one
// of the accepted project/organization permission paths. The app middleware
// is not the only guard: repository calls enforce permissions independently.
func authorizeProjectMembershipTx(ctx context.Context, tx pgx.Tx, actorUserID, organizationID, projectID, projectPermission, organizationPermission string) error {
	lockClause := "FOR SHARE OF p, om, rb"
	query := `
SELECT rb.id::text
FROM tenancy.projects p
JOIN tenancy.organizations o ON o.id = p.organization_id AND o.status = 'active'
JOIN tenancy.organization_memberships om
  ON om.organization_id = p.organization_id AND om.user_id = $2::uuid AND om.status = 'active'
JOIN iam.role_bindings rb
  ON rb.organization_id = p.organization_id AND rb.user_id = om.user_id
JOIN iam.roles r ON r.id = rb.role_id AND r.scope_type = rb.scope_type
JOIN iam.role_permissions rp ON rp.role_id = r.id AND rp.scope_type = r.scope_type
WHERE p.organization_id = $1::uuid
  AND p.id = $3::uuid
  AND p.status = 'active'
  AND (
      (rb.scope_type = 'project' AND rb.project_id = p.id
       AND EXISTS (
           SELECT 1 FROM tenancy.project_memberships actor_pm
           WHERE actor_pm.organization_id = p.organization_id
             AND actor_pm.project_id = p.id
             AND actor_pm.user_id = om.user_id
             AND actor_pm.status = 'active'
       )
       AND rp.permission_key = $4)
      OR
      (rb.scope_type = 'organization' AND rb.project_id IS NULL
       AND rp.permission_key = $5)
  )
ORDER BY CASE WHEN rb.scope_type = 'project' THEN 0 ELSE 1 END
LIMIT 1 ` + lockClause
	var bindingID string
	err := tx.QueryRow(ctx, query, organizationID, actorUserID, projectID, projectPermission, organizationPermission).Scan(&bindingID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrForbidden
	}
	if err != nil {
		return fmt.Errorf("authorize project membership operation: %w", err)
	}
	return nil
}

func lockProjectForIAMChange(ctx context.Context, tx pgx.Tx, organizationID, projectID string) (string, error) {
	var creatorID string
	err := tx.QueryRow(ctx, `
SELECT p.created_by_user_id::text
FROM tenancy.projects p
JOIN tenancy.organizations o ON o.id = p.organization_id
WHERE p.organization_id = $1::uuid AND p.id = $2::uuid
  AND p.status = 'active' AND o.status = 'active'
FOR UPDATE OF p
`, organizationID, projectID).Scan(&creatorID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("lock project for IAM change: %w", err)
	}
	return creatorID, nil
}

func lockProjectMember(ctx context.Context, tx pgx.Tx, organizationID, projectID, memberUserID string) (string, []string, error) {
	var status string
	err := tx.QueryRow(ctx, `
SELECT pm.status
FROM tenancy.project_memberships pm
WHERE pm.organization_id = $1::uuid AND pm.project_id = $2::uuid AND pm.user_id = $3::uuid
FOR UPDATE
`, organizationID, projectID, memberUserID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil, ErrNotFound
	}
	if err != nil {
		return "", nil, fmt.Errorf("lock project membership: %w", err)
	}
	rows, err := tx.Query(ctx, `
SELECT r.role_key
FROM iam.role_bindings rb
JOIN iam.roles r ON r.id = rb.role_id
WHERE rb.organization_id = $1::uuid
  AND rb.project_id = $2::uuid
  AND rb.user_id = $3::uuid
  AND rb.scope_type = 'project'
ORDER BY r.role_key
FOR UPDATE OF rb
`, organizationID, projectID, memberUserID)
	if err != nil {
		return "", nil, fmt.Errorf("load project member roles: %w", err)
	}
	roles := make([]string, 0, 1)
	for rows.Next() {
		var role string
		if err := rows.Scan(&role); err != nil {
			rows.Close()
			return "", nil, fmt.Errorf("scan project member role: %w", err)
		}
		roles = append(roles, role)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return "", nil, fmt.Errorf("iterate project member roles: %w", err)
	}
	rows.Close()
	return status, roles, nil
}

func ensureAnotherActiveProjectAdmin(ctx context.Context, tx pgx.Tx, organizationID, projectID, targetUserID string) error {
	var count int
	err := tx.QueryRow(ctx, `
SELECT COUNT(DISTINCT pm.user_id)
FROM tenancy.project_memberships pm
JOIN iam.role_bindings rb
  ON rb.organization_id = pm.organization_id
 AND rb.project_id = pm.project_id
 AND rb.user_id = pm.user_id
 AND rb.scope_type = 'project'
JOIN iam.roles r ON r.id = rb.role_id AND r.scope_type = 'project' AND r.role_key = 'admin'
WHERE pm.organization_id = $1::uuid
  AND pm.project_id = $2::uuid
  AND pm.status = 'active'
  AND pm.user_id <> $3::uuid
  AND app_private.is_active_organization_member_for_project(
      pm.organization_id, pm.project_id, pm.user_id
  )
`, organizationID, projectID, targetUserID).Scan(&count)
	if err != nil {
		return fmt.Errorf("count remaining active project administrators: %w", err)
	}
	if count == 0 {
		return ErrConflict
	}
	return nil
}

func replaceProjectRoleTx(ctx context.Context, tx pgx.Tx, actorUserID, organizationID, projectID, memberUserID, roleKey string) error {
	if _, err := tx.Exec(ctx, `
DELETE FROM iam.role_bindings
WHERE organization_id = $1::uuid AND project_id = $2::uuid AND user_id = $3::uuid AND scope_type = 'project'
`, organizationID, projectID, memberUserID); err != nil {
		return fmt.Errorf("remove previous project role bindings: %w", err)
	}
	result, err := tx.Exec(ctx, `
INSERT INTO iam.role_bindings (
    organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id
)
SELECT $1::uuid, $2::uuid, $3::uuid, 'project', r.id, $4::uuid
FROM iam.roles r
WHERE r.scope_type = 'project' AND r.role_key = $5
`, organizationID, projectID, memberUserID, actorUserID, roleKey)
	if err != nil {
		return fmt.Errorf("grant project role: %w", err)
	}
	if result.RowsAffected() != 1 {
		return errors.New("requested project system role does not exist")
	}
	return nil
}

func getProjectMemberTx(ctx context.Context, tx pgx.Tx, organizationID, projectID, memberUserID string) (ProjectMember, error) {
	var member ProjectMember
	err := tx.QueryRow(ctx, `
SELECT u.id::text,
       COALESCE(u.email, ''),
       COALESCE(u.display_name, ''),
       pm.status,
       (pr.created_by_user_id = pm.user_id) AS is_project_creator,
       pm.joined_at,
       pm.created_at,
       COALESCE(
           array_agg(DISTINCT r.role_key) FILTER (WHERE r.role_key IS NOT NULL),
           ARRAY[]::text[]
       )
FROM tenancy.project_memberships pm
JOIN identity.users u ON u.id = pm.user_id
JOIN tenancy.projects pr ON pr.organization_id = pm.organization_id AND pr.id = pm.project_id
LEFT JOIN iam.role_bindings rb
  ON rb.organization_id = pm.organization_id
 AND rb.project_id = pm.project_id
 AND rb.user_id = pm.user_id
 AND rb.scope_type = 'project'
LEFT JOIN iam.roles r ON r.id = rb.role_id AND r.scope_type = 'project'
WHERE pm.organization_id = $1::uuid AND pm.project_id = $2::uuid AND pm.user_id = $3::uuid
GROUP BY u.id, u.email, u.display_name, pm.status, pr.created_by_user_id, pm.joined_at, pm.created_at
`, organizationID, projectID, memberUserID).Scan(
		&member.UserID, &member.Email, &member.DisplayName, &member.Status, &member.IsProjectCreator, &member.JoinedAt, &member.CreatedAt, &member.Roles,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProjectMember{}, ErrNotFound
	}
	if err != nil {
		return ProjectMember{}, fmt.Errorf("read project member: %w", err)
	}
	sort.Strings(member.Roles)
	if member.Roles == nil {
		member.Roles = []string{}
	}
	return member, nil
}

func insertProjectMembershipAuditEvent(ctx context.Context, tx pgx.Tx, actorUserID, organizationID, targetUserID, action string, metadata map[string]any) error {
	payload, err := json.Marshal(metadata)
	if err != nil {
		return fmt.Errorf("marshal project membership audit metadata: %w", err)
	}
	_, err = tx.Exec(ctx, `
INSERT INTO audit.events (organization_id, actor_user_id, target_user_id, action, metadata)
VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5::jsonb)
`, organizationID, actorUserID, targetUserID, action, string(payload))
	if err != nil {
		return fmt.Errorf("insert append-only project membership audit event: %w", err)
	}
	return nil
}

var _ ProjectMembershipRepository = (*Repository)(nil)
