package tenancy

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
)

const (
	defaultPageSize = 50
	maxPageSize     = 100
)

var slugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)

type Service interface {
	CreateOrganization(ctx context.Context, userID, name, slug string) (Organization, error)
	ListOrganizations(ctx context.Context, userID string, pageSize int, pageToken string) (Page[Organization], error)
	GetOrganization(ctx context.Context, userID, organizationID string) (Organization, error)
	CreateProject(ctx context.Context, userID, organizationID, name, slug string) (Project, error)
	ListProjects(ctx context.Context, userID, organizationID string, pageSize int, pageToken string) (Page[Project], error)
	GetProject(ctx context.Context, userID, projectID string) (Project, error)
}

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

func (r *Repository) CreateOrganization(ctx context.Context, userID, name, slug string) (Organization, error) {
	if r == nil || r.db == nil {
		return Organization{}, errors.New("tenancy repository is not configured")
	}
	name, slug, err := validateNameAndSlug(name, slug)
	if err != nil {
		return Organization{}, err
	}
	if !IsUUID(userID) {
		return Organization{}, ErrInvalidInput
	}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return Organization{}, fmt.Errorf("begin organization transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := dbscope.SetTenantContext(ctx, tx, userID, ""); err != nil {
		return Organization{}, fmt.Errorf("set organization creator context: %w", err)
	}

	var org Organization
	err = tx.QueryRow(ctx, `
INSERT INTO tenancy.organizations (name, slug, status, created_by_user_id)
VALUES ($1, $2, 'active', $3::uuid)
RETURNING id::text, name, slug, status, created_at
`, name, slug, userID).Scan(&org.ID, &org.Name, &org.Slug, &org.Status, &org.CreatedAt)
	if err != nil {
		return Organization{}, translateDatabaseError("create organization", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, userID, org.ID); err != nil {
		return Organization{}, fmt.Errorf("set created organization context: %w", err)
	}

	if _, err = tx.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (organization_id, user_id, status, joined_at)
VALUES ($1::uuid, $2::uuid, 'active', now())
`, org.ID, userID); err != nil {
		return Organization{}, fmt.Errorf("create organization owner membership: %w", err)
	}

	command, err := tx.Exec(ctx, `
INSERT INTO iam.role_bindings (
    organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id
)
SELECT $1::uuid, NULL, $2::uuid, 'organization', id, $2::uuid
FROM iam.roles
WHERE scope_type = 'organization' AND role_key = 'owner'
`, org.ID, userID)
	if err != nil {
		return Organization{}, fmt.Errorf("grant organization owner role: %w", err)
	}
	if command.RowsAffected() != 1 {
		return Organization{}, errors.New("organization owner system role is missing")
	}
	if err := recordAuditEvent(ctx, tx, org.ID, userID, userID, "organization.created", map[string]any{
		"name": org.Name, "slug": org.Slug, "root_user_id": userID,
	}); err != nil {
		return Organization{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Organization{}, fmt.Errorf("commit organization transaction: %w", err)
	}
	return org, nil
}

func (r *Repository) ListOrganizations(ctx context.Context, userID string, pageSize int, pageToken string) (Page[Organization], error) {
	if r == nil || r.db == nil {
		return Page[Organization]{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(userID) {
		return Page[Organization]{}, ErrInvalidInput
	}
	pageSize, cursor, err := normalizePage(pageSize, pageToken)
	if err != nil {
		return Page[Organization]{}, err
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, "")
	if err != nil {
		return Page[Organization]{}, fmt.Errorf("begin organization list transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
SELECT o.id::text, o.name, o.slug, o.status, o.created_at
FROM tenancy.organizations o
JOIN tenancy.organization_memberships m ON m.organization_id = o.id
WHERE m.user_id = $1::uuid
  AND m.status = 'active'
  AND o.status = 'active'
  AND ($2::uuid IS NULL OR o.id > $2::uuid)
ORDER BY o.id
LIMIT $3
`, userID, nullableString(cursor), pageSize+1)
	if err != nil {
		return Page[Organization]{}, fmt.Errorf("list organizations: %w", err)
	}
	items := make([]Organization, 0, pageSize+1)
	for rows.Next() {
		var item Organization
		if err := rows.Scan(&item.ID, &item.Name, &item.Slug, &item.Status, &item.CreatedAt); err != nil {
			rows.Close()
			return Page[Organization]{}, fmt.Errorf("scan organization: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return Page[Organization]{}, fmt.Errorf("iterate organizations: %w", err)
	}
	rows.Close()
	if err := tx.Commit(ctx); err != nil {
		return Page[Organization]{}, fmt.Errorf("commit organization list: %w", err)
	}
	return makePage(items, pageSize), nil
}

func (r *Repository) GetOrganization(ctx context.Context, userID, organizationID string) (Organization, error) {
	if r == nil || r.db == nil {
		return Organization{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(userID) || !IsUUID(organizationID) {
		return Organization{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return Organization{}, fmt.Errorf("begin organization read transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var org Organization
	err = tx.QueryRow(ctx, `
SELECT o.id::text, o.name, o.slug, o.status, o.created_at
FROM tenancy.organizations o
JOIN tenancy.organization_memberships m ON m.organization_id = o.id
WHERE o.id = $1::uuid
  AND m.user_id = $2::uuid
  AND m.status = 'active'
  AND o.status <> 'deleted'
`, organizationID, userID).Scan(&org.ID, &org.Name, &org.Slug, &org.Status, &org.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Organization{}, ErrNotFound
	}
	if err != nil {
		return Organization{}, fmt.Errorf("get organization: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Organization{}, fmt.Errorf("commit organization read: %w", err)
	}
	return org, nil
}

func (r *Repository) CreateProject(ctx context.Context, userID, organizationID, name, slug string) (Project, error) {
	if r == nil || r.db == nil {
		return Project{}, errors.New("tenancy repository is not configured")
	}
	name, slug, err := validateNameAndSlug(name, slug)
	if err != nil {
		return Project{}, err
	}
	if !IsUUID(userID) || !IsUUID(organizationID) {
		return Project{}, ErrInvalidInput
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return Project{}, fmt.Errorf("begin tenant-scoped project transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock mutable membership, organization and role-binding rows while
	// provisioning the project. The IAM permission catalog is read-only to
	// the API and is intentionally not row-locked.
	var permissionBindingID string
	err = tx.QueryRow(ctx, `
SELECT rb.id::text
FROM tenancy.organization_memberships om
JOIN tenancy.organizations o ON o.id = om.organization_id
JOIN iam.role_bindings rb
  ON rb.organization_id = om.organization_id
 AND rb.user_id = om.user_id
 AND rb.scope_type = 'organization'
 AND rb.project_id IS NULL
JOIN iam.role_permissions rp
  ON rp.scope_type = rb.scope_type
 AND rp.role_id = rb.role_id
WHERE om.organization_id = $1::uuid
  AND om.user_id = $2::uuid
  AND om.status = 'active'
  AND o.status = 'active'
  AND rp.permission_key = 'projects.create'
LIMIT 1
FOR SHARE OF om, o, rb
`, organizationID, userID).Scan(&permissionBindingID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrForbidden
	}
	if err != nil {
		return Project{}, fmt.Errorf("check project creation permission: %w", err)
	}

	var project Project
	err = tx.QueryRow(ctx, `
INSERT INTO tenancy.projects (
    organization_id, name, slug, status, created_by_user_id
)
VALUES ($1::uuid, $2, $3, 'active', $4::uuid)
RETURNING id::text, organization_id::text, name, slug, status, created_at
`, organizationID, name, slug, userID).Scan(
		&project.ID, &project.OrganizationID, &project.Name, &project.Slug, &project.Status, &project.CreatedAt,
	)
	if err != nil {
		return Project{}, translateDatabaseError("create project", err)
	}

	if _, err := tx.Exec(ctx, `
INSERT INTO tenancy.project_memberships (organization_id, project_id, user_id, status)
VALUES ($1::uuid, $2::uuid, $3::uuid, 'active')
`, organizationID, project.ID, userID); err != nil {
		return Project{}, fmt.Errorf("create project creator membership: %w", err)
	}

	command, err := tx.Exec(ctx, `
INSERT INTO iam.role_bindings (
    organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id
)
SELECT $1::uuid, $2::uuid, $3::uuid, 'project', id, $3::uuid
FROM iam.roles
WHERE scope_type = 'project' AND role_key = 'admin'
`, organizationID, project.ID, userID)
	if err != nil {
		return Project{}, fmt.Errorf("grant project administrator role: %w", err)
	}
	if command.RowsAffected() != 1 {
		return Project{}, errors.New("project admin system role is missing")
	}

	if err := tx.Commit(ctx); err != nil {
		return Project{}, fmt.Errorf("commit project transaction: %w", err)
	}
	return project, nil
}

func (r *Repository) ListProjects(ctx context.Context, userID, organizationID string, pageSize int, pageToken string) (Page[Project], error) {
	if r == nil || r.db == nil {
		return Page[Project]{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(userID) || !IsUUID(organizationID) {
		return Page[Project]{}, ErrInvalidInput
	}
	pageSize, cursor, err := normalizePage(pageSize, pageToken)
	if err != nil {
		return Page[Project]{}, err
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return Page[Project]{}, fmt.Errorf("begin tenant-scoped project list: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
SELECT p.id::text, p.organization_id::text, p.name, p.slug, p.status, p.created_at
FROM tenancy.projects p
WHERE p.organization_id = $1::uuid
  AND p.status <> 'deleted'
  AND p.id > COALESCE($2::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
  AND (
      EXISTS (
          SELECT 1
          FROM tenancy.project_memberships pm
          JOIN tenancy.organization_memberships om
            ON om.organization_id = pm.organization_id AND om.user_id = pm.user_id
          WHERE pm.organization_id = p.organization_id
            AND pm.project_id = p.id
            AND pm.user_id = $3::uuid
            AND pm.status = 'active'
            AND om.status = 'active'
      )
      OR EXISTS (
          SELECT 1
          FROM tenancy.organization_memberships om
          JOIN iam.role_bindings rb
            ON rb.organization_id = om.organization_id
           AND rb.user_id = om.user_id
           AND rb.scope_type = 'organization'
           AND rb.project_id IS NULL
          JOIN iam.role_permissions rp
            ON rp.scope_type = rb.scope_type AND rp.role_id = rb.role_id
          WHERE om.organization_id = p.organization_id
            AND om.user_id = $3::uuid
            AND om.status = 'active'
            AND rp.permission_key = 'projects.read'
      )
  )
ORDER BY p.id
LIMIT $4
`, organizationID, nullableString(cursor), userID, pageSize+1)
	if err != nil {
		return Page[Project]{}, fmt.Errorf("list projects: %w", err)
	}

	items := make([]Project, 0, pageSize+1)
	for rows.Next() {
		var item Project
		if err := rows.Scan(&item.ID, &item.OrganizationID, &item.Name, &item.Slug, &item.Status, &item.CreatedAt); err != nil {
			rows.Close()
			return Page[Project]{}, fmt.Errorf("scan project: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return Page[Project]{}, fmt.Errorf("iterate projects: %w", err)
	}
	rows.Close()
	if err := tx.Commit(ctx); err != nil {
		return Page[Project]{}, fmt.Errorf("commit project list: %w", err)
	}
	return makePage(items, pageSize), nil
}

func (r *Repository) GetProject(ctx context.Context, userID, projectID string) (Project, error) {
	if r == nil || r.db == nil {
		return Project{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(userID) || !IsUUID(projectID) {
		return Project{}, ErrInvalidInput
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, "")
	if err != nil {
		return Project{}, fmt.Errorf("begin tenant-scoped project lookup: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var project Project
	err = tx.QueryRow(ctx, `
SELECT p.id::text, p.organization_id::text, p.name, p.slug, p.status, p.created_at
FROM tenancy.projects p
WHERE p.id = $1::uuid
  AND p.status <> 'deleted'
  AND (
      EXISTS (
          SELECT 1
          FROM tenancy.project_memberships pm
          JOIN tenancy.organization_memberships om
            ON om.organization_id = pm.organization_id AND om.user_id = pm.user_id
          WHERE pm.organization_id = p.organization_id
            AND pm.project_id = p.id
            AND pm.user_id = $2::uuid
            AND pm.status = 'active'
            AND om.status = 'active'
      )
      OR EXISTS (
          SELECT 1
          FROM tenancy.organization_memberships om
          JOIN iam.role_bindings rb
            ON rb.organization_id = om.organization_id
           AND rb.user_id = om.user_id
           AND rb.scope_type = 'organization'
           AND rb.project_id IS NULL
          JOIN iam.role_permissions rp
            ON rp.scope_type = rb.scope_type AND rp.role_id = rb.role_id
          WHERE om.organization_id = p.organization_id
            AND om.user_id = $2::uuid
            AND om.status = 'active'
            AND rp.permission_key = 'projects.read'
      )
  )
`, projectID, userID).Scan(
		&project.ID, &project.OrganizationID, &project.Name, &project.Slug, &project.Status, &project.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, ErrNotFound
	}
	if err != nil {
		return Project{}, fmt.Errorf("get project: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Project{}, fmt.Errorf("commit project lookup: %w", err)
	}
	return project, nil
}

func validateNameAndSlug(name, slug string) (string, string, error) {
	name = strings.TrimSpace(name)
	slug = strings.TrimSpace(slug)
	if name == "" || len([]rune(name)) > 150 || slug == "" || len(slug) > 63 || !slugPattern.MatchString(slug) {
		return "", "", ErrInvalidInput
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", "", ErrInvalidInput
		}
	}
	return name, slug, nil
}

func normalizePage(pageSize int, pageToken string) (int, string, error) {
	if pageSize == 0 {
		pageSize = defaultPageSize
	}
	if pageSize < 1 || pageSize > maxPageSize {
		return 0, "", ErrInvalidInput
	}
	pageToken = strings.TrimSpace(pageToken)
	if pageToken != "" && !IsUUID(pageToken) {
		return 0, "", ErrInvalidInput
	}
	return pageSize, pageToken, nil
}

func makePage[T interface{ GetID() string }](items []T, pageSize int) Page[T] {
	page := Page[T]{Items: items}
	if len(items) > pageSize {
		page.Items = items[:pageSize]
		page.NextPageToken = page.Items[len(page.Items)-1].GetID()
	}
	return page
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func IsUUID(value string) bool {
	return uuidPattern.MatchString(value)
}

func translateDatabaseError(operation string, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if pgErr.Code == "23505" {
			return fmt.Errorf("%s: %w", operation, ErrConflict)
		}
		if pgErr.Code == "23503" || pgErr.Code == "23514" || pgErr.Code == "22P02" {
			return fmt.Errorf("%s: %w", operation, ErrInvalidInput)
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}
