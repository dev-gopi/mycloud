package iam

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const PolicyDocumentVersion = "2026-12-07"

var (
	ErrInvalidPolicy              = errors.New("invalid IAM policy")
	ErrPolicyNotFound             = errors.New("IAM policy not found")
	ErrPolicyConflict             = errors.New("IAM policy already exists or binding conflicts")
	policyNamePattern             = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.-]{0,63}$`)
	statementIDPattern            = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)
	resourcePatternPattern        = regexp.MustCompile(`^mycloud:organization:[0-9a-fA-F-]{36}(:\*|:project:(\*|[0-9a-fA-F-]{36})(:resource:(\*|[0-9a-fA-F-]{36}))?)?$`)
	projectResourcePatternPattern = regexp.MustCompile(`^mycloud:organization:[0-9a-fA-F-]{36}:project:[0-9a-fA-F-]{36}(:resource:(\*|[0-9a-fA-F-]{36}))?$`)
)

// ReservedPolicyActions remain role-managed so a custom policy cannot grant,
// revoke or deny its own policy-administration and membership-control path.
var reservedPolicyActions = map[string]struct{}{
	"iam.policies.manage":          {},
	"iam.policies.read":            {},
	"iam.role_bindings.manage":     {},
	"organizations.members.manage": {},
	"organizations.delete":         {},
}

type PolicyStatement struct {
	SID       string   `json:"sid,omitempty"`
	Effect    string   `json:"effect"`
	Actions   []string `json:"actions"`
	Resources []string `json:"resources"`
}

type PolicyDocument struct {
	Version    string            `json:"version"`
	Statements []PolicyStatement `json:"statements"`
}

type Policy struct {
	ID             string         `json:"id"`
	OrganizationID string         `json:"organization_id"`
	ProjectID      string         `json:"project_id,omitempty"`
	ScopeType      string         `json:"scope_type"`
	Name           string         `json:"name"`
	Description    string         `json:"description"`
	Document       PolicyDocument `json:"document"`
	Revision       int            `json:"revision"`
	CreatedBy      string         `json:"created_by_user_id"`
	UpdatedBy      string         `json:"updated_by_user_id"`
	CreatedAt      time.Time      `json:"created_at"`
	UpdatedAt      time.Time      `json:"updated_at"`
}

type CreatePolicyInput struct {
	ScopeType   string         `json:"scope_type"`
	ProjectID   string         `json:"project_id,omitempty"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Document    PolicyDocument `json:"document"`
}

type UpdatePolicyInput struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Document    PolicyDocument `json:"document"`
}

type PolicyBinding struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"organization_id"`
	PolicyID       string    `json:"policy_id"`
	ScopeType      string    `json:"scope_type"`
	PrincipalType  string    `json:"principal_type"`
	PrincipalID    string    `json:"principal_id"`
	CreatedBy      string    `json:"created_by_user_id"`
	CreatedAt      time.Time `json:"created_at"`
}

type AttachPolicyInput struct {
	PrincipalType string `json:"principal_type"`
	PrincipalID   string `json:"principal_id"`
}

type PolicyApplication interface {
	CreatePolicy(context.Context, string, string, CreatePolicyInput) (Policy, error)
	ListPolicies(context.Context, string, string) ([]Policy, error)
	UpdatePolicy(context.Context, string, string, string, UpdatePolicyInput) (Policy, error)
	DeletePolicy(context.Context, string, string, string) error
	ListPolicyBindings(context.Context, string, string, string) ([]PolicyBinding, error)
	AttachPolicy(context.Context, string, string, string, AttachPolicyInput) (PolicyBinding, error)
	DetachPolicy(context.Context, string, string, string) error
	ListPolicyCatalog(context.Context, string, string, string) (PolicyCatalog, error)
}

// ValidatePolicyDocument performs syntax, scope and delegation-safety checks.
// Permission-catalog membership is checked transactionally by the repository.
func ValidatePolicyDocument(organizationID, projectID, scopeType string, document PolicyDocument) error {
	if !isUUID(organizationID) || (scopeType != ScopeOrganization && scopeType != ScopeProject) {
		return ErrInvalidPolicy
	}
	if scopeType == ScopeOrganization && projectID != "" || scopeType == ScopeProject && !isUUID(projectID) {
		return ErrInvalidPolicy
	}
	if document.Version != PolicyDocumentVersion || len(document.Statements) == 0 || len(document.Statements) > 50 {
		return ErrInvalidPolicy
	}
	seenSID := make(map[string]struct{}, len(document.Statements))
	for _, statement := range document.Statements {
		if statement.Effect != "Allow" && statement.Effect != "Deny" {
			return ErrInvalidPolicy
		}
		if statement.SID != "" {
			if !statementIDPattern.MatchString(statement.SID) {
				return ErrInvalidPolicy
			}
			if _, exists := seenSID[statement.SID]; exists {
				return ErrInvalidPolicy
			}
			seenSID[statement.SID] = struct{}{}
		}
		if len(statement.Actions) == 0 || len(statement.Actions) > 25 || len(statement.Resources) == 0 || len(statement.Resources) > 25 {
			return ErrInvalidPolicy
		}
		seenActions := make(map[string]struct{}, len(statement.Actions))
		for _, action := range statement.Actions {
			if action != strings.TrimSpace(action) || len(action) > 128 || !permissionPattern.MatchString(action) {
				return ErrInvalidPolicy
			}
			if _, reserved := reservedPolicyActions[action]; reserved {
				return fmt.Errorf("reserved IAM action %q: %w", action, ErrInvalidPolicy)
			}
			if _, exists := seenActions[action]; exists {
				return ErrInvalidPolicy
			}
			seenActions[action] = struct{}{}
		}
		seenResources := make(map[string]struct{}, len(statement.Resources))
		for _, resource := range statement.Resources {
			if resource != strings.ToLower(resource) || !validPolicyResource(organizationID, projectID, scopeType, resource) {
				return ErrInvalidPolicy
			}
			if _, exists := seenResources[resource]; exists {
				return ErrInvalidPolicy
			}
			seenResources[resource] = struct{}{}
		}
	}
	encoded, err := json.Marshal(document)
	if err != nil || len(encoded) > 16*1024 {
		return ErrInvalidPolicy
	}
	return nil
}

func ValidatePolicyName(name, description string) error {
	if name != strings.TrimSpace(name) || !policyNamePattern.MatchString(name) || len(description) > 512 || strings.ContainsRune(description, '\x00') {
		return ErrInvalidPolicy
	}
	return nil
}

func validPolicyResource(organizationID, projectID, scopeType, resource string) bool {
	if scopeType == ScopeProject {
		if !projectResourcePatternPattern.MatchString(resource) {
			return false
		}
		prefix := "mycloud:organization:" + organizationID + ":project:" + projectID
		return strings.HasPrefix(strings.ToLower(resource), strings.ToLower(prefix))
	}
	if !resourcePatternPattern.MatchString(resource) {
		return false
	}
	prefix := "mycloud:organization:" + organizationID
	return strings.HasPrefix(strings.ToLower(resource), strings.ToLower(prefix))
}

func CanonicalResourceARN(scope Scope) string {
	if scope.ResourceARN != "" {
		return strings.ToLower(scope.ResourceARN)
	}
	if scope.Type == ScopeProject {
		if scope.OrganizationID == "" {
			return ""
		}
		return "mycloud:organization:" + strings.ToLower(scope.OrganizationID) + ":project:" + strings.ToLower(scope.ProjectID)
	}
	return "mycloud:organization:" + strings.ToLower(scope.OrganizationID)
}

func (r *Repository) CreatePolicy(ctx context.Context, actorUserID, organizationID string, input CreatePolicyInput) (Policy, error) {
	if r == nil || r.db == nil {
		return Policy{}, ErrNotConfigured
	}
	if !isUUID(actorUserID) || !isUUID(organizationID) || ValidatePolicyName(input.Name, input.Description) != nil || ValidatePolicyDocument(organizationID, input.ProjectID, input.ScopeType, input.Document) != nil {
		return Policy{}, ErrInvalidPolicy
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return Policy{}, fmt.Errorf("begin policy creation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := reservePolicyCapacity(ctx, tx, organizationID); err != nil {
		return Policy{}, err
	}
	if err := validateCatalogActions(ctx, tx, input.ScopeType, input.Document); err != nil {
		return Policy{}, err
	}
	document, _ := json.Marshal(input.Document)
	policy, err := insertPolicy(ctx, tx, actorUserID, organizationID, input, document)
	if err != nil {
		return Policy{}, err
	}
	if err := appendPolicyAudit(ctx, tx, actorUserID, organizationID, "iam.policy.created", policy.ID, map[string]any{"policy_name": policy.Name, "scope_type": policy.ScopeType, "project_id": policy.ProjectID}); err != nil {
		return Policy{}, fmt.Errorf("append policy audit event: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Policy{}, fmt.Errorf("commit policy creation: %w", err)
	}
	return policy, nil
}

func (r *Repository) ListPolicies(ctx context.Context, actorUserID, organizationID string) ([]Policy, error) {
	if r == nil || r.db == nil {
		return nil, ErrNotConfigured
	}
	if !isUUID(actorUserID) || !isUUID(organizationID) {
		return nil, ErrInvalidPolicy
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return nil, fmt.Errorf("begin policy list: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `SELECT id::text, organization_id::text, COALESCE(project_id::text,''), scope_type, name, description, document, revision, created_by_user_id::text, updated_by_user_id::text, created_at, updated_at FROM iam.policies WHERE organization_id=$1::uuid ORDER BY scope_type, name`, organizationID)
	if err != nil {
		return nil, fmt.Errorf("list IAM policies: %w", err)
	}
	defer rows.Close()
	policies := make([]Policy, 0)
	for rows.Next() {
		policy, scanErr := scanPolicy(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("scan IAM policy: %w", scanErr)
		}
		policies = append(policies, policy)
		if len(policies) > 250 {
			return nil, errors.New("IAM policy account limit exceeded")
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit policy list: %w", err)
	}
	return policies, nil
}

func (r *Repository) UpdatePolicy(ctx context.Context, actorUserID, organizationID, policyID string, input UpdatePolicyInput) (Policy, error) {
	if r == nil || r.db == nil {
		return Policy{}, ErrNotConfigured
	}
	if !isUUID(actorUserID) || !isUUID(organizationID) || !isUUID(policyID) || ValidatePolicyName(input.Name, input.Description) != nil {
		return Policy{}, ErrInvalidPolicy
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return Policy{}, fmt.Errorf("begin policy update: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var scopeType, projectID string
	if err := tx.QueryRow(ctx, `SELECT scope_type, COALESCE(project_id::text,'') FROM iam.policies WHERE organization_id=$1::uuid AND id=$2::uuid FOR UPDATE`, organizationID, policyID).Scan(&scopeType, &projectID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Policy{}, ErrPolicyNotFound
		}
		return Policy{}, fmt.Errorf("load IAM policy for update: %w", err)
	}
	if ValidatePolicyDocument(organizationID, projectID, scopeType, input.Document) != nil {
		return Policy{}, ErrInvalidPolicy
	}
	if err := validateCatalogActions(ctx, tx, scopeType, input.Document); err != nil {
		return Policy{}, err
	}
	document, _ := json.Marshal(input.Document)
	policy, err := updatePolicyRow(ctx, tx, actorUserID, organizationID, policyID, input, document)
	if err != nil {
		return Policy{}, err
	}
	if err := appendPolicyAudit(ctx, tx, actorUserID, organizationID, "iam.policy.updated", policy.ID, map[string]any{"policy_name": policy.Name, "revision": policy.Revision, "project_id": policy.ProjectID}); err != nil {
		return Policy{}, fmt.Errorf("append policy audit event: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Policy{}, fmt.Errorf("commit policy update: %w", err)
	}
	return policy, nil
}

func (r *Repository) DeletePolicy(ctx context.Context, actorUserID, organizationID, policyID string) error {
	if r == nil || r.db == nil {
		return ErrNotConfigured
	}
	if !isUUID(actorUserID) || !isUUID(organizationID) || !isUUID(policyID) {
		return ErrInvalidPolicy
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return fmt.Errorf("begin policy deletion: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var name, scopeType, projectID string
	if err := tx.QueryRow(ctx, `DELETE FROM iam.policies WHERE organization_id=$1::uuid AND id=$2::uuid RETURNING name, scope_type, COALESCE(project_id::text,'')`, organizationID, policyID).Scan(&name, &scopeType, &projectID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPolicyNotFound
		}
		return fmt.Errorf("delete IAM policy: %w", err)
	}
	if err := appendPolicyAudit(ctx, tx, actorUserID, organizationID, "iam.policy.deleted", policyID, map[string]any{"policy_name": name, "scope_type": scopeType, "project_id": projectID}); err != nil {
		return fmt.Errorf("append policy audit event: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit policy deletion: %w", err)
	}
	return nil
}

func (r *Repository) ListPolicyBindings(ctx context.Context, actorUserID, organizationID, policyID string) ([]PolicyBinding, error) {
	if r == nil || r.db == nil {
		return nil, ErrNotConfigured
	}
	if !isUUID(actorUserID) || !isUUID(organizationID) || !isUUID(policyID) {
		return nil, ErrInvalidPolicy
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return nil, fmt.Errorf("begin policy binding list: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `SELECT id::text, organization_id::text, policy_id::text, scope_type, CASE WHEN principal_user_id IS NOT NULL THEN 'user' ELSE 'role' END, COALESCE(principal_user_id::text, principal_role_id::text), created_by_user_id::text, created_at FROM iam.policy_bindings WHERE organization_id=$1::uuid AND policy_id=$2::uuid ORDER BY created_at, id`, organizationID, policyID)
	if err != nil {
		return nil, fmt.Errorf("list IAM policy bindings: %w", err)
	}
	defer rows.Close()
	bindings := make([]PolicyBinding, 0)
	for rows.Next() {
		var item PolicyBinding
		if err := rows.Scan(&item.ID, &item.OrganizationID, &item.PolicyID, &item.ScopeType, &item.PrincipalType, &item.PrincipalID, &item.CreatedBy, &item.CreatedAt); err != nil {
			return nil, err
		}
		bindings = append(bindings, item)
		if len(bindings) > 500 {
			return nil, errors.New("IAM policy attachment limit exceeded")
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit policy binding list: %w", err)
	}
	return bindings, nil
}

func (r *Repository) AttachPolicy(ctx context.Context, actorUserID, organizationID, policyID string, input AttachPolicyInput) (PolicyBinding, error) {
	if r == nil || r.db == nil {
		return PolicyBinding{}, ErrNotConfigured
	}
	if !isUUID(actorUserID) || !isUUID(organizationID) || !isUUID(policyID) || !isUUID(input.PrincipalID) || (input.PrincipalType != "user" && input.PrincipalType != "role") {
		return PolicyBinding{}, ErrInvalidPolicy
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return PolicyBinding{}, fmt.Errorf("begin policy attachment: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var scopeType, projectID string
	if err := tx.QueryRow(ctx, `SELECT scope_type, COALESCE(project_id::text,'') FROM iam.policies WHERE organization_id=$1::uuid AND id=$2::uuid FOR UPDATE`, organizationID, policyID).Scan(&scopeType, &projectID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return PolicyBinding{}, ErrPolicyNotFound
		}
		return PolicyBinding{}, fmt.Errorf("load IAM policy for attachment: %w", err)
	}
	var attachmentCount int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM iam.policy_bindings WHERE organization_id=$1::uuid AND policy_id=$2::uuid`, organizationID, policyID).Scan(&attachmentCount); err != nil {
		return PolicyBinding{}, fmt.Errorf("count IAM policy attachments: %w", err)
	}
	if attachmentCount >= 500 {
		return PolicyBinding{}, ErrPolicyConflict
	}
	if input.PrincipalType == "user" {
		var active bool
		err = tx.QueryRow(ctx, `SELECT app_private.is_active_policy_user_target($1::uuid, NULLIF($2,'')::uuid, $3::uuid)`, organizationID, projectID, input.PrincipalID).Scan(&active)
		if err != nil {
			return PolicyBinding{}, fmt.Errorf("validate IAM policy user principal: %w", err)
		}
		if !active {
			return PolicyBinding{}, ErrPolicyConflict
		}
	}
	var binding PolicyBinding
	binding.OrganizationID, binding.PolicyID, binding.ScopeType = organizationID, policyID, scopeType
	binding.PrincipalType, binding.PrincipalID, binding.CreatedBy = input.PrincipalType, input.PrincipalID, actorUserID
	query := `INSERT INTO iam.policy_bindings (organization_id,policy_id,scope_type,principal_user_id,principal_role_id,created_by_user_id) VALUES ($1::uuid,$2::uuid,$3,$4::uuid,NULL,$5::uuid) RETURNING id::text, created_at`
	if input.PrincipalType == "role" {
		query = `INSERT INTO iam.policy_bindings (organization_id,policy_id,scope_type,principal_user_id,principal_role_id,created_by_user_id) VALUES ($1::uuid,$2::uuid,$3,NULL,$4::uuid,$5::uuid) RETURNING id::text, created_at`
	}
	if err := tx.QueryRow(ctx, query, organizationID, policyID, scopeType, input.PrincipalID, actorUserID).Scan(&binding.ID, &binding.CreatedAt); err != nil {
		if isConstraintViolation(err) {
			return PolicyBinding{}, ErrPolicyConflict
		}
		return PolicyBinding{}, fmt.Errorf("attach IAM policy: %w", err)
	}
	if err := appendPolicyAudit(ctx, tx, actorUserID, organizationID, "iam.policy.attached", policyID, map[string]any{"binding_id": binding.ID, "principal_type": input.PrincipalType, "principal_id": input.PrincipalID, "scope_type": scopeType, "project_id": projectID}); err != nil {
		return PolicyBinding{}, fmt.Errorf("append policy audit event: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return PolicyBinding{}, fmt.Errorf("commit policy attachment: %w", err)
	}
	return binding, nil
}

func (r *Repository) DetachPolicy(ctx context.Context, actorUserID, organizationID, bindingID string) error {
	if r == nil || r.db == nil {
		return ErrNotConfigured
	}
	if !isUUID(actorUserID) || !isUUID(organizationID) || !isUUID(bindingID) {
		return ErrInvalidPolicy
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return fmt.Errorf("begin policy detachment: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var policyID, scopeType, principalType, principalID string
	if err := tx.QueryRow(ctx, `DELETE FROM iam.policy_bindings WHERE organization_id=$1::uuid AND id=$2::uuid RETURNING policy_id::text, scope_type, CASE WHEN principal_user_id IS NOT NULL THEN 'user' ELSE 'role' END, COALESCE(principal_user_id::text, principal_role_id::text)`, organizationID, bindingID).Scan(&policyID, &scopeType, &principalType, &principalID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPolicyNotFound
		}
		return fmt.Errorf("detach IAM policy: %w", err)
	}
	if err := appendPolicyAudit(ctx, tx, actorUserID, organizationID, "iam.policy.detached", policyID, map[string]any{"binding_id": bindingID, "principal_type": principalType, "principal_id": principalID, "scope_type": scopeType}); err != nil {
		return fmt.Errorf("append policy audit event: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit policy detachment: %w", err)
	}
	return nil
}

func reservePolicyCapacity(ctx context.Context, tx pgx.Tx, organizationID string) error {
	// Serialize policy creation within one account so concurrent requests cannot
	// exceed the bounded policy inventory.
	var lockedOrganizationID string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM tenancy.organizations WHERE id=$1::uuid FOR UPDATE`, organizationID).Scan(&lockedOrganizationID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPolicyNotFound
		}
		return fmt.Errorf("lock organization for policy capacity: %w", err)
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM iam.policies WHERE organization_id=$1::uuid`, organizationID).Scan(&count); err != nil {
		return fmt.Errorf("count organization IAM policies: %w", err)
	}
	if count >= 250 {
		return ErrPolicyConflict
	}
	return nil
}

func validateCatalogActions(ctx context.Context, tx pgx.Tx, scopeType string, document PolicyDocument) error {
	unique := make(map[string]struct{})
	actions := make([]string, 0)
	for _, statement := range document.Statements {
		for _, action := range statement.Actions {
			if _, ok := unique[action]; ok {
				continue
			}
			unique[action] = struct{}{}
			actions = append(actions, action)
		}
	}
	var count int
	if err := tx.QueryRow(ctx, `
SELECT count(DISTINCT permission_key)
FROM iam.permissions
WHERE permission_key = ANY($1::text[])
  AND ($2 = 'organization' OR scope_type = 'project')`, actions, scopeType).Scan(&count); err != nil {
		return fmt.Errorf("validate IAM policy actions: %w", err)
	}
	if count != len(actions) {
		return ErrInvalidPolicy
	}
	return nil
}

func insertPolicy(ctx context.Context, tx pgx.Tx, actorUserID, organizationID string, input CreatePolicyInput, document []byte) (Policy, error) {
	row := tx.QueryRow(ctx, `
INSERT INTO iam.policies (
    organization_id, project_id, scope_type, name, description, document,
    created_by_user_id, updated_by_user_id
)
VALUES ($1::uuid, NULLIF($2,'')::uuid, $3, $4, $5, $6::jsonb, $7::uuid, $7::uuid)
RETURNING id::text, organization_id::text, COALESCE(project_id::text,''), scope_type,
          name, description, document, revision, created_by_user_id::text,
          updated_by_user_id::text, created_at, updated_at`,
		organizationID, input.ProjectID, input.ScopeType, input.Name, input.Description, document, actorUserID)
	policy, err := scanPolicy(row)
	if err != nil {
		if isConstraintViolation(err) {
			return Policy{}, ErrPolicyConflict
		}
		return Policy{}, fmt.Errorf("insert IAM policy: %w", err)
	}
	return policy, nil
}

func updatePolicyRow(ctx context.Context, tx pgx.Tx, actorUserID, organizationID, policyID string, input UpdatePolicyInput, document []byte) (Policy, error) {
	row := tx.QueryRow(ctx, `
UPDATE iam.policies
   SET name=$3, description=$4, document=$5::jsonb,
       revision=revision+1, updated_by_user_id=$2::uuid, updated_at=now()
 WHERE organization_id=$1::uuid AND id=$6::uuid
RETURNING id::text, organization_id::text, COALESCE(project_id::text,''), scope_type,
          name, description, document, revision, created_by_user_id::text,
          updated_by_user_id::text, created_at, updated_at`,
		organizationID, actorUserID, input.Name, input.Description, document, policyID)
	policy, err := scanPolicy(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Policy{}, ErrPolicyNotFound
		}
		if isConstraintViolation(err) {
			return Policy{}, ErrPolicyConflict
		}
		return Policy{}, fmt.Errorf("update IAM policy: %w", err)
	}
	return policy, nil
}

func appendPolicyAudit(ctx context.Context, tx pgx.Tx, actorUserID, organizationID, action, policyID string, metadata map[string]any) error {
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
INSERT INTO audit.events (organization_id, actor_user_id, action, metadata)
VALUES ($1::uuid, $2::uuid, $3, $4::jsonb)`, organizationID, actorUserID, action, encoded)
	return err
}

type rowScanner interface{ Scan(...any) error }

func scanPolicy(row rowScanner) (Policy, error) {
	var policy Policy
	var document []byte
	if err := row.Scan(&policy.ID, &policy.OrganizationID, &policy.ProjectID, &policy.ScopeType, &policy.Name, &policy.Description, &document, &policy.Revision, &policy.CreatedBy, &policy.UpdatedBy, &policy.CreatedAt, &policy.UpdatedAt); err != nil {
		return Policy{}, err
	}
	if err := json.Unmarshal(document, &policy.Document); err != nil {
		return Policy{}, err
	}
	return policy, nil
}

func isConstraintViolation(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	return pgErr.Code == "23505" || pgErr.Code == "23503" || pgErr.Code == "23514"
}

var _ PolicyApplication = (*Repository)(nil)
