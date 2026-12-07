package iam

import (
	"context"
	"fmt"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
)

type Repository struct {
	db dbscope.Beginner
}

func NewRepository(db dbscope.Beginner) *Repository { return &Repository{db: db} }

// Authorize performs a deny-by-default, scope-aware RBAC decision. Organization
// roles grant only organization-scoped permissions. Project permissions require
// an active project membership and an explicit project-scoped role binding.
// This avoids implicit privilege inheritance from an organization into every
// project. Project lookups run inside a transaction with transaction-local
// tenant context because tenancy.projects is protected by PostgreSQL RLS.
func (r *Repository) Authorize(ctx context.Context, request AuthorizationRequest) (Decision, error) {
	if err := request.Validate(); err != nil {
		return Decision{}, err
	}
	if r == nil || r.db == nil {
		return Decision{}, ErrNotConfigured
	}

	var organizationID any
	if request.Scope.OrganizationID != "" {
		organizationID = request.Scope.OrganizationID
	}
	var projectID any
	if request.Scope.ProjectID != "" {
		projectID = request.Scope.ProjectID
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, request.SubjectUserID, request.Scope.OrganizationID)
	if err != nil {
		return Decision{}, fmt.Errorf("begin tenant-scoped authorization transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	const query = `
WITH rbac AS (
    SELECT EXISTS (
        SELECT 1
        FROM identity.users u
        JOIN tenancy.organization_memberships om
          ON om.user_id = u.id
         AND om.status = 'active'
        JOIN tenancy.organizations o
          ON o.id = om.organization_id
         AND o.status = 'active'
        JOIN iam.role_bindings rb
          ON rb.organization_id = om.organization_id
         AND rb.user_id = om.user_id
        JOIN iam.roles r
          ON r.id = rb.role_id
         AND r.scope_type = rb.scope_type
        JOIN iam.role_permissions rp
          ON rp.role_id = r.id
         AND rp.scope_type = r.scope_type
        JOIN iam.permissions p
          ON p.scope_type = rp.scope_type
         AND p.permission_key = rp.permission_key
        WHERE u.id = $1::uuid
          AND u.status = 'active'
          AND p.permission_key = $2
          AND rb.scope_type = $3
          AND ($4::uuid IS NULL OR rb.organization_id = $4::uuid)
          AND (
              (
                  $3 = 'organization'
                  AND rb.project_id IS NULL
                  AND rb.organization_id = $4::uuid
              )
              OR
              (
                  $3 = 'project'
                  AND rb.project_id = $5::uuid
                  AND EXISTS (
                      SELECT 1
                      FROM tenancy.projects pr
                      JOIN tenancy.project_memberships pm
                        ON pm.organization_id = pr.organization_id
                       AND pm.project_id = pr.id
                       AND pm.user_id = u.id
                       AND pm.status = 'active'
                      WHERE pr.id = $5::uuid
                        AND pr.organization_id = rb.organization_id
                        AND pr.status = 'active'
                  )
              )
          )
    ) AS allowed
), policy AS (
    SELECT policy_allows, policy_denies
      FROM app_private.evaluate_iam_policies(
          $1::uuid, $4::uuid, $5::uuid, $2::text, $6::text
      )
)
SELECT
    CASE
      WHEN COALESCE((SELECT policy_denies FROM policy), FALSE) THEN FALSE
      WHEN (SELECT allowed FROM rbac) OR COALESCE((SELECT policy_allows FROM policy), FALSE) THEN TRUE
      ELSE FALSE
    END AS allowed,
    CASE
      WHEN COALESCE((SELECT policy_denies FROM policy), FALSE) THEN 'explicit_policy_deny'
      WHEN (SELECT allowed FROM rbac) THEN 'matched_role_permission'
      WHEN COALESCE((SELECT policy_allows FROM policy), FALSE) THEN 'matched_custom_policy'
      ELSE 'no_matching_role_or_policy'
    END AS reason
`
	resourceARN := CanonicalResourceARN(request.Scope)
	var allowed bool
	var reason string
	if err := tx.QueryRow(ctx, query,
		request.SubjectUserID,
		request.Action,
		request.Scope.Type,
		organizationID,
		projectID,
		resourceARN,
	).Scan(&allowed, &reason); err != nil {
		return Decision{}, fmt.Errorf("evaluate IAM permission %q: %w", request.Action, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Decision{}, fmt.Errorf("commit IAM authorization transaction: %w", err)
	}
	return Decision{Allowed: allowed, Reason: reason}, nil
}

var _ Authorizer = (*Repository)(nil)
