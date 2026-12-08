package iam

import (
	"context"
	"fmt"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
)

// RoleCatalogItem describes a built-in role that can receive a policy
// attachment. Role definitions remain system-managed; this catalogue is
// read-only to organization members.
type RoleCatalogItem struct {
	ID          string `json:"id"`
	ScopeType   string `json:"scope_type"`
	RoleKey     string `json:"role_key"`
	DisplayName string `json:"display_name"`
	IsSystem    bool   `json:"is_system"`
}

// PermissionCatalogItem is an exact action key accepted by policy documents.
type PermissionCatalogItem struct {
	ScopeType     string `json:"scope_type"`
	PermissionKey string `json:"permission_key"`
	Description   string `json:"description"`
}

// PolicyCatalog contains the role and permission choices for one policy scope.
type PolicyCatalog struct {
	ScopeType   string                  `json:"scope_type"`
	Roles       []RoleCatalogItem       `json:"roles"`
	Permissions []PermissionCatalogItem `json:"permissions"`
}

func (r *Repository) ListPolicyCatalog(ctx context.Context, actorUserID, organizationID, scopeType string) (PolicyCatalog, error) {
	if r == nil || r.db == nil {
		return PolicyCatalog{}, ErrNotConfigured
	}
	if !isUUID(actorUserID) || !isUUID(organizationID) || (scopeType != ScopeOrganization && scopeType != ScopeProject) {
		return PolicyCatalog{}, ErrInvalidPolicy
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return PolicyCatalog{}, fmt.Errorf("begin IAM catalog transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var active bool
	if err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1
      FROM tenancy.organization_memberships om
      JOIN tenancy.organizations o ON o.id = om.organization_id AND o.status = 'active'
      JOIN identity.users u ON u.id = om.user_id AND u.status = 'active'
     WHERE om.organization_id = $1::uuid
       AND om.user_id = $2::uuid
       AND om.status = 'active'
)`, organizationID, actorUserID).Scan(&active); err != nil {
		return PolicyCatalog{}, fmt.Errorf("verify IAM catalog membership: %w", err)
	}
	if !active {
		return PolicyCatalog{}, ErrPolicyNotFound
	}

	catalog := PolicyCatalog{
		ScopeType:   scopeType,
		Roles:       make([]RoleCatalogItem, 0),
		Permissions: make([]PermissionCatalogItem, 0),
	}
	roleRows, err := tx.Query(ctx, `
SELECT id::text, scope_type, role_key, display_name, is_system
  FROM iam.roles
 WHERE scope_type = $1
 ORDER BY role_key`, scopeType)
	if err != nil {
		return PolicyCatalog{}, fmt.Errorf("list IAM role catalogue: %w", err)
	}
	for roleRows.Next() {
		var item RoleCatalogItem
		if err := roleRows.Scan(&item.ID, &item.ScopeType, &item.RoleKey, &item.DisplayName, &item.IsSystem); err != nil {
			roleRows.Close()
			return PolicyCatalog{}, fmt.Errorf("scan IAM role catalogue: %w", err)
		}
		catalog.Roles = append(catalog.Roles, item)
		if len(catalog.Roles) > 100 {
			roleRows.Close()
			return PolicyCatalog{}, ErrPolicyConflict
		}
	}
	if err := roleRows.Err(); err != nil {
		roleRows.Close()
		return PolicyCatalog{}, fmt.Errorf("iterate IAM role catalogue: %w", err)
	}
	roleRows.Close()

	permissionRows, err := tx.Query(ctx, `
SELECT scope_type, permission_key, description
  FROM iam.permissions
 WHERE scope_type = $1
 ORDER BY permission_key`, scopeType)
	if err != nil {
		return PolicyCatalog{}, fmt.Errorf("list IAM permission catalogue: %w", err)
	}
	for permissionRows.Next() {
		var item PermissionCatalogItem
		if err := permissionRows.Scan(&item.ScopeType, &item.PermissionKey, &item.Description); err != nil {
			permissionRows.Close()
			return PolicyCatalog{}, fmt.Errorf("scan IAM permission catalogue: %w", err)
		}
		catalog.Permissions = append(catalog.Permissions, item)
		if len(catalog.Permissions) > 500 {
			permissionRows.Close()
			return PolicyCatalog{}, ErrPolicyConflict
		}
	}
	if err := permissionRows.Err(); err != nil {
		permissionRows.Close()
		return PolicyCatalog{}, fmt.Errorf("iterate IAM permission catalogue: %w", err)
	}
	permissionRows.Close()

	if err := tx.Commit(ctx); err != nil {
		return PolicyCatalog{}, fmt.Errorf("commit IAM catalog transaction: %w", err)
	}
	return catalog, nil
}
