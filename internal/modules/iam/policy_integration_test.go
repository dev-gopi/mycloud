package iam

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
)

func TestCustomPolicyEvaluationIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	apiPool, cleanupPool := openIAMIntegrationPools(t, ctx)

	suffixBytes := make([]byte, 8)
	if _, err := rand.Read(suffixBytes); err != nil {
		t.Fatal(err)
	}
	suffix := hex.EncodeToString(suffixBytes)
	issuer := "https://iam-policy-test.invalid"
	createUser := func(subject, displayName string) string {
		t.Helper()
		var id string
		if err := cleanupPool.QueryRow(ctx, `INSERT INTO identity.users (issuer,subject,email,email_verified,display_name) VALUES ($1,$2,$3,TRUE,$4) RETURNING id::text`, issuer, subject+"-"+suffix, subject+"-"+suffix+"@example.test", displayName).Scan(&id); err != nil {
			t.Fatalf("create IAM fixture user %s: %v", subject, err)
		}
		return id
	}
	rootID := createUser("root", "Policy Root")
	memberID := createUser("member", "Policy Member")
	nonProjectMemberID := createUser("nonproject", "Non Project Member")

	bootstrapTx, err := cleanupPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bootstrapTx.Rollback(ctx) }()
	if err := dbscope.SetTenantContext(ctx, bootstrapTx, rootID, ""); err != nil {
		t.Fatalf("set organization creation context: %v", err)
	}
	var organizationID string
	if err := bootstrapTx.QueryRow(ctx, `INSERT INTO tenancy.organizations (name,slug,created_by_user_id) VALUES ($1,$2,$3::uuid) RETURNING id::text`, "Policy Test "+suffix, "policy-test-"+suffix, rootID).Scan(&organizationID); err != nil {
		t.Fatalf("create policy test organization: %v", err)
	}
	if err := dbscope.SetTenantContext(ctx, bootstrapTx, rootID, organizationID); err != nil {
		t.Fatalf("set policy organization context: %v", err)
	}
	for _, userID := range []string{rootID, memberID, nonProjectMemberID} {
		if _, err := bootstrapTx.Exec(ctx, `INSERT INTO tenancy.organization_memberships (organization_id,user_id,status) VALUES ($1::uuid,$2::uuid,'active')`, organizationID, userID); err != nil {
			t.Fatalf("create organization membership: %v", err)
		}
	}
	if _, err := bootstrapTx.Exec(ctx, `INSERT INTO iam.role_bindings (organization_id,project_id,user_id,scope_type,role_id,granted_by_user_id) SELECT $1::uuid,NULL,$2::uuid,'organization',id,$2::uuid FROM iam.roles WHERE scope_type='organization' AND role_key='owner'`, organizationID, rootID); err != nil {
		t.Fatalf("grant root role: %v", err)
	}
	if _, err := bootstrapTx.Exec(ctx, `INSERT INTO iam.role_bindings (organization_id,project_id,user_id,scope_type,role_id,granted_by_user_id) SELECT $1::uuid,NULL,$2::uuid,'organization',id,$3::uuid FROM iam.roles WHERE scope_type='organization' AND role_key='member'`, organizationID, memberID, rootID); err != nil {
		t.Fatalf("grant member role: %v", err)
	}
	if _, err := bootstrapTx.Exec(ctx, `INSERT INTO iam.role_bindings (organization_id,project_id,user_id,scope_type,role_id,granted_by_user_id) SELECT $1::uuid,NULL,$2::uuid,'organization',id,$3::uuid FROM iam.roles WHERE scope_type='organization' AND role_key='member'`, organizationID, nonProjectMemberID, rootID); err != nil {
		t.Fatalf("grant non-project member role: %v", err)
	}
	var projectID string
	if err := bootstrapTx.QueryRow(ctx, `INSERT INTO tenancy.projects (organization_id,name,slug,created_by_user_id) VALUES ($1::uuid,'Policy Project',$2,$3::uuid) RETURNING id::text`, organizationID, "policy-project-"+suffix, rootID).Scan(&projectID); err != nil {
		t.Fatalf("create policy project: %v", err)
	}
	if _, err := bootstrapTx.Exec(ctx, `INSERT INTO tenancy.project_memberships (organization_id,project_id,user_id,status) VALUES ($1::uuid,$2::uuid,$3::uuid,'active')`, organizationID, projectID, rootID); err != nil {
		t.Fatalf("create root project membership: %v", err)
	}
	if _, err := bootstrapTx.Exec(ctx, `INSERT INTO iam.role_bindings (organization_id,project_id,user_id,scope_type,role_id,granted_by_user_id) SELECT $1::uuid,$2::uuid,$3::uuid,'project',id,$3::uuid FROM iam.roles WHERE scope_type='project' AND role_key='admin'`, organizationID, projectID, rootID); err != nil {
		t.Fatalf("grant root project admin: %v", err)
	}
	if _, err := bootstrapTx.Exec(ctx, `INSERT INTO tenancy.project_memberships (organization_id,project_id,user_id,status) VALUES ($1::uuid,$2::uuid,$3::uuid,'active')`, organizationID, projectID, memberID); err != nil {
		t.Fatalf("create member project membership: %v", err)
	}
	if _, err := bootstrapTx.Exec(ctx, `INSERT INTO iam.role_bindings (organization_id,project_id,user_id,scope_type,role_id,granted_by_user_id) SELECT $1::uuid,$2::uuid,$3::uuid,'project',id,$4::uuid FROM iam.roles WHERE scope_type='project' AND role_key='developer'`, organizationID, projectID, memberID, rootID); err != nil {
		t.Fatalf("grant member developer role: %v", err)
	}
	if err := bootstrapTx.Commit(ctx); err != nil {
		t.Fatalf("commit IAM policy fixtures: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cleanupCancel()
		cleanupTx, err := dbscope.BeginTenantTx(cleanupCtx, cleanupPool, rootID, organizationID)
		if err != nil {
			t.Errorf("begin policy fixture cleanup: %v", err)
			return
		}
		if _, err := cleanupTx.Exec(cleanupCtx, `DELETE FROM tenancy.organizations WHERE id=$1::uuid`, organizationID); err != nil {
			_ = cleanupTx.Rollback(cleanupCtx)
			t.Errorf("delete policy test organization: %v", err)
			return
		}
		if err := cleanupTx.Commit(cleanupCtx); err != nil {
			t.Errorf("commit policy fixture cleanup: %v", err)
			return
		}
		if _, err := cleanupPool.Exec(cleanupCtx, `DELETE FROM identity.users WHERE id=$1::uuid OR id=$2::uuid OR id=$3::uuid`, rootID, memberID, nonProjectMemberID); err != nil {
			t.Errorf("delete policy test users: %v", err)
		}
	})

	repository := NewRepository(apiPool)
	organizationCatalog, err := repository.ListPolicyCatalog(ctx, rootID, organizationID, ScopeOrganization)
	if err != nil {
		t.Fatalf("list organization IAM catalogue: %v", err)
	}
	var hasPolicyRead bool
	for _, permission := range organizationCatalog.Permissions {
		if permission.PermissionKey == "iam.policies.read" {
			hasPolicyRead = true
			break
		}
	}
	if !hasPolicyRead || len(organizationCatalog.Roles) == 0 {
		t.Fatalf("organization IAM catalogue is incomplete: %+v", organizationCatalog)
	}
	projectCatalog, err := repository.ListPolicyCatalog(ctx, rootID, organizationID, ScopeProject)
	if err != nil {
		t.Fatalf("list project IAM catalogue: %v", err)
	}
	var developerRoleID string
	for _, role := range projectCatalog.Roles {
		if role.RoleKey == "developer" {
			developerRoleID = role.ID
			break
		}
	}
	if developerRoleID == "" {
		t.Fatalf("project developer role missing from catalogue: %+v", projectCatalog.Roles)
	}
	projectResource := "mycloud:organization:" + organizationID + ":project:" + projectID
	createPolicy := func(name, effect, action string) Policy {
		t.Helper()
		policy, err := repository.CreatePolicy(ctx, rootID, organizationID, CreatePolicyInput{
			ScopeType: ScopeProject,
			ProjectID: projectID,
			Name:      name + "-" + suffix,
			Document: PolicyDocument{Version: PolicyDocumentVersion, Statements: []PolicyStatement{{
				SID: "PolicyStatement", Effect: effect, Actions: []string{action}, Resources: []string{projectResource},
			}}},
		})
		if err != nil {
			t.Fatalf("create %s policy: %v", effect, err)
		}
		return policy
	}
	attachUser := func(policyID, userID string) {
		t.Helper()
		if _, err := repository.AttachPolicy(ctx, rootID, organizationID, policyID, AttachPolicyInput{PrincipalType: "user", PrincipalID: userID}); err != nil {
			t.Fatalf("attach policy to user: %v", err)
		}
	}

	denyMember := createPolicy("DenyCreate", "Deny", "compute.instances.create")
	attachUser(denyMember.ID, memberID)
	decision, err := repository.Authorize(ctx, AuthorizationRequest{SubjectUserID: memberID, Action: "compute.instances.create", Scope: Scope{Type: ScopeProject, OrganizationID: organizationID, ProjectID: projectID}})
	if err != nil {
		t.Fatalf("authorize explicitly denied member: %v", err)
	}
	if decision.Allowed || decision.Reason != "explicit_policy_deny" {
		t.Fatalf("member decision = %+v, want explicit deny", decision)
	}

	allowMember := createPolicy("AllowDelete", "Allow", "compute.instances.delete")
	attachUser(allowMember.ID, memberID)
	decision, err = repository.Authorize(ctx, AuthorizationRequest{SubjectUserID: memberID, Action: "compute.instances.delete", Scope: Scope{Type: ScopeProject, OrganizationID: organizationID, ProjectID: projectID}})
	if err != nil {
		t.Fatalf("authorize custom allow: %v", err)
	}
	if !decision.Allowed || decision.Reason != "matched_custom_policy" {
		t.Fatalf("custom allow decision = %+v, want matched_custom_policy", decision)
	}

	rolePolicy := createPolicy("DeveloperDelete", "Allow", "compute.instances.delete")
	if _, err := repository.AttachPolicy(ctx, rootID, organizationID, rolePolicy.ID, AttachPolicyInput{PrincipalType: "role", PrincipalID: developerRoleID}); err != nil {
		t.Fatalf("attach policy to project developer role: %v", err)
	}
	decision, err = repository.Authorize(ctx, AuthorizationRequest{SubjectUserID: memberID, Action: "compute.instances.delete", Scope: Scope{Type: ScopeProject, OrganizationID: organizationID, ProjectID: projectID}})
	if err != nil {
		t.Fatalf("authorize role-attached custom policy: %v", err)
	}
	if !decision.Allowed || decision.Reason != "matched_custom_policy" {
		t.Fatalf("role-attached policy decision = %+v, want matched_custom_policy", decision)
	}

	denyRoot := createPolicy("DenyRoot", "Deny", "compute.instances.create")
	attachUser(denyRoot.ID, rootID)
	decision, err = repository.Authorize(ctx, AuthorizationRequest{SubjectUserID: rootID, Action: "compute.instances.create", Scope: Scope{Type: ScopeProject, OrganizationID: organizationID, ProjectID: projectID}})
	if err != nil {
		t.Fatalf("authorize protected root: %v", err)
	}
	if !decision.Allowed || decision.Reason == "explicit_policy_deny" {
		t.Fatalf("root decision = %+v, want root protected from custom identity policy deny", decision)
	}

	if _, err := repository.AttachPolicy(ctx, rootID, organizationID, allowMember.ID, AttachPolicyInput{PrincipalType: "user", PrincipalID: nonProjectMemberID}); !errors.Is(err, ErrPolicyConflict) {
		t.Fatalf("attach project policy to non-project member error = %v, want ErrPolicyConflict", err)
	}
}
