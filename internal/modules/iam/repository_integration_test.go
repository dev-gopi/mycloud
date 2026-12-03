package iam

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
)

func TestAuthorizationRepositoryIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	pool, cleanupPool := openIAMIntegrationPools(t, ctx)

	suffixBytes := make([]byte, 8)
	if _, err := rand.Read(suffixBytes); err != nil {
		t.Fatal(err)
	}
	suffix := hex.EncodeToString(suffixBytes)
	issuer := "https://iam-test.invalid"
	ownerEmail := "iam-owner-" + suffix + "@example.test"
	memberEmail := "iam-member-" + suffix + "@example.test"

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var ownerID, memberID, organizationID, projectID, otherProjectID string
	if err := tx.QueryRow(ctx, `INSERT INTO identity.users (issuer, subject, email, email_verified, display_name) VALUES ($1,$2,$3,TRUE,'IAM Owner') RETURNING id::text`, issuer, "owner-"+suffix, ownerEmail).Scan(&ownerID); err != nil {
		t.Fatalf("create owner: %v", err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO identity.users (issuer, subject, email, email_verified, display_name) VALUES ($1,$2,$3,TRUE,'IAM Member') RETURNING id::text`, issuer, "member-"+suffix, memberEmail).Scan(&memberID); err != nil {
		t.Fatalf("create member: %v", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, ownerID, ""); err != nil {
		t.Fatalf("set organization creator context: %v", err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO tenancy.organizations (name, slug, created_by_user_id) VALUES ($1,$2,$3::uuid) RETURNING id::text`, "IAM Test "+suffix, "iam-test-"+suffix, ownerID).Scan(&organizationID); err != nil {
		t.Fatalf("create organization: %v", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, ownerID, organizationID); err != nil {
		t.Fatalf("set organization tenant context: %v", err)
	}
	// Bootstrap only the creator's own membership. RLS intentionally does not
	// let a creator add another user until the owner role has been granted.
	if _, err := tx.Exec(ctx, `INSERT INTO tenancy.organization_memberships (organization_id,user_id,status) VALUES ($1::uuid,$2::uuid,'active')`, organizationID, ownerID); err != nil {
		t.Fatalf("create owner organization membership: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO iam.role_bindings (organization_id,project_id,user_id,scope_type,role_id,granted_by_user_id) SELECT $1::uuid,NULL,$2::uuid,'organization',id,$2::uuid FROM iam.roles WHERE scope_type='organization' AND role_key='owner'`, organizationID, ownerID); err != nil {
		t.Fatalf("grant owner organization role: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO tenancy.organization_memberships (organization_id,user_id,status) VALUES ($1::uuid,$2::uuid,'active')`, organizationID, memberID); err != nil {
		t.Fatalf("create member organization membership: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO iam.role_bindings (organization_id,project_id,user_id,scope_type,role_id,granted_by_user_id) SELECT $1::uuid,NULL,$2::uuid,'organization',id,$3::uuid FROM iam.roles WHERE scope_type='organization' AND role_key='member'`, organizationID, memberID, ownerID); err != nil {
		t.Fatalf("grant member organization role: %v", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, ownerID, organizationID); err != nil {
		t.Fatalf("set owner tenant context: %v", err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO tenancy.projects (organization_id,name,slug,created_by_user_id) VALUES ($1::uuid,'IAM Project',$2,$3::uuid) RETURNING id::text`, organizationID, "iam-project-"+suffix, ownerID).Scan(&projectID); err != nil {
		t.Fatalf("create project: %v", err)
	}
	if err := tx.QueryRow(ctx, `INSERT INTO tenancy.projects (organization_id,name,slug,created_by_user_id) VALUES ($1::uuid,'Other Project',$2,$3::uuid) RETURNING id::text`, organizationID, "iam-other-project-"+suffix, ownerID).Scan(&otherProjectID); err != nil {
		t.Fatalf("create other project: %v", err)
	}
	// Bootstrap the project creator's own membership and admin binding first;
	// only then may the test owner add the ordinary project member.
	if _, err := tx.Exec(ctx, `INSERT INTO tenancy.project_memberships (organization_id,project_id,user_id,status) VALUES ($1::uuid,$2::uuid,$3::uuid,'active')`, organizationID, projectID, ownerID); err != nil {
		t.Fatalf("create project owner membership: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO iam.role_bindings (organization_id,project_id,user_id,scope_type,role_id,granted_by_user_id) SELECT $1::uuid,$2::uuid,$3::uuid,'project',id,$3::uuid FROM iam.roles WHERE scope_type='project' AND role_key='admin'`, organizationID, projectID, ownerID); err != nil {
		t.Fatalf("grant project admin: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO tenancy.project_memberships (organization_id,project_id,user_id,status) VALUES ($1::uuid,$2::uuid,$3::uuid,'active')`, organizationID, projectID, memberID); err != nil {
		t.Fatalf("create project member membership: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO iam.role_bindings (organization_id,project_id,user_id,scope_type,role_id,granted_by_user_id) SELECT $1::uuid,$2::uuid,$3::uuid,'project',id,$4::uuid FROM iam.roles WHERE scope_type='project' AND role_key='developer'`, organizationID, projectID, memberID, ownerID); err != nil {
		t.Fatalf("grant project developer: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit fixtures: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		cleanupTx, err := dbscope.BeginTenantTx(cleanupCtx, pool, ownerID, organizationID)
		if err != nil {
			t.Errorf("begin scoped IAM project cleanup: %v", err)
			return
		}
		if _, err := cleanupTx.Exec(cleanupCtx, `DELETE FROM tenancy.projects WHERE organization_id=$1::uuid`, organizationID); err != nil {
			_ = cleanupTx.Rollback(cleanupCtx)
			t.Errorf("delete IAM fixture projects: %v", err)
			return
		}
		if err := cleanupTx.Commit(cleanupCtx); err != nil {
			t.Errorf("commit IAM project cleanup: %v", err)
			return
		}
		statements := []struct {
			query string
			args  []any
		}{
			{`DELETE FROM iam.role_bindings WHERE organization_id=$1::uuid`, []any{organizationID}},
			{`DELETE FROM tenancy.project_memberships WHERE organization_id=$1::uuid`, []any{organizationID}},
			{`DELETE FROM tenancy.organization_memberships WHERE organization_id=$1::uuid`, []any{organizationID}},
			{`DELETE FROM tenancy.organizations WHERE id=$1::uuid`, []any{organizationID}},
			{`DELETE FROM identity.users WHERE id=$1::uuid OR id=$2::uuid`, []any{ownerID, memberID}},
		}
		for _, statement := range statements {
			if _, err := cleanupPool.Exec(cleanupCtx, statement.query, statement.args...); err != nil {
				t.Errorf("cleanup IAM fixture: %v", err)
				return
			}
		}
	})

	repository := NewRepository(pool)
	updateScoped := func(query string, args ...any) {
		t.Helper()
		scopedTx, err := dbscope.BeginTenantTx(ctx, pool, ownerID, organizationID)
		if err != nil {
			t.Fatalf("begin scoped IAM fixture update: %v", err)
		}
		defer func() { _ = scopedTx.Rollback(ctx) }()
		if _, err := scopedTx.Exec(ctx, query, args...); err != nil {
			t.Fatalf("update scoped IAM fixture: %v", err)
		}
		if err := scopedTx.Commit(ctx); err != nil {
			t.Fatalf("commit scoped IAM fixture update: %v", err)
		}
	}
	check := func(subject, action, scopeType, orgID, projectID string, want bool) {
		t.Helper()
		decision, err := repository.Authorize(ctx, AuthorizationRequest{
			SubjectUserID: subject,
			Action:        action,
			Scope:         Scope{Type: scopeType, OrganizationID: orgID, ProjectID: projectID},
		})
		if err != nil {
			t.Fatalf("Authorize(%s, %s) error = %v", subject, action, err)
		}
		if decision.Allowed != want {
			t.Fatalf("Authorize(%s, %s, %s) allowed = %v, want %v (reason=%s)", subject, action, scopeType, decision.Allowed, want, decision.Reason)
		}
	}

	check(ownerID, "organizations.members.manage", ScopeOrganization, organizationID, "", true)
	check(ownerID, "organizations.members.read", ScopeOrganization, organizationID, "", true)
	check(memberID, "organizations.members.manage", ScopeOrganization, organizationID, "", false)
	check(memberID, "organizations.members.read", ScopeOrganization, organizationID, "", false)
	check(memberID, "compute.instances.create", ScopeProject, organizationID, projectID, true)
	check(ownerID, "compute.instances.create", ScopeProject, organizationID, projectID, true)
	check(memberID, "compute.instances.create", ScopeProject, organizationID, otherProjectID, false)
	check(ownerID, "compute.instances.create", ScopeProject, "", otherProjectID, false)

	updateScoped(`UPDATE tenancy.project_memberships SET status='suspended' WHERE organization_id=$1::uuid AND project_id=$2::uuid AND user_id=$3::uuid`, organizationID, projectID, memberID)
	check(memberID, "compute.instances.create", ScopeProject, organizationID, projectID, false)
	updateScoped(`UPDATE tenancy.project_memberships SET status='active' WHERE organization_id=$1::uuid AND project_id=$2::uuid AND user_id=$3::uuid`, organizationID, projectID, memberID)
	updateScoped(`UPDATE tenancy.organization_memberships SET status='suspended' WHERE organization_id=$1::uuid AND user_id=$2::uuid`, organizationID, memberID)
	check(memberID, "compute.instances.create", ScopeProject, organizationID, projectID, false)
}
