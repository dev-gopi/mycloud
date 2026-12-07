package tenancy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
)

func TestOrganizationAndProjectMembershipManagementIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	pool, cleanupPool := openTenancyIntegrationPools(t, ctx)

	suffixBytes := make([]byte, 8)
	if _, err := rand.Read(suffixBytes); err != nil {
		t.Fatal(err)
	}
	suffix := hex.EncodeToString(suffixBytes)
	issuer := "https://membership-test.invalid"
	ownerSubject := "owner-" + suffix
	memberSubject := "member-" + suffix
	newProjectMemberSubject := "project-member-" + suffix
	ownerEmail := "owner-" + suffix + "@example.test"
	memberEmail := "member-" + suffix + "@example.test"
	newProjectMemberEmail := "project-member-" + suffix + "@example.test"

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var ownerID, memberID, newProjectMemberID, organizationID, projectID string
	if err := tx.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'Membership Owner') RETURNING id::text
`, issuer, ownerSubject, ownerEmail).Scan(&ownerID); err != nil {
		t.Fatalf("create owner user: %v", err)
	}
	if err := tx.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'Membership Member') RETURNING id::text
`, issuer, memberSubject, memberEmail).Scan(&memberID); err != nil {
		t.Fatalf("create member user: %v", err)
	}
	if err := tx.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'Project Membership Test User') RETURNING id::text
`, issuer, newProjectMemberSubject, newProjectMemberEmail).Scan(&newProjectMemberID); err != nil {
		t.Fatalf("create new project member user: %v", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, ownerID, ""); err != nil {
		t.Fatalf("set organization creator context: %v", err)
	}
	if err := tx.QueryRow(ctx, `
INSERT INTO tenancy.organizations (name, slug, created_by_user_id)
VALUES ($1, $2, $3::uuid) RETURNING id::text
`, "Membership Test "+suffix, "membership-test-"+suffix, ownerID).Scan(&organizationID); err != nil {
		t.Fatalf("create organization: %v", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, ownerID, organizationID); err != nil {
		t.Fatalf("set organization tenant context: %v", err)
	}
	// The organization creator may bootstrap only their own active membership.
	// Grant the owner role before adding the ordinary member through RLS.
	if _, err := tx.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (organization_id, user_id, status, joined_at)
VALUES ($1::uuid, $2::uuid, 'active', NOW())
`, organizationID, ownerID); err != nil {
		t.Fatalf("create owner organization membership: %v", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO iam.role_bindings (organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id)
SELECT $1::uuid, NULL, $2::uuid, 'organization', r.id, $2::uuid
FROM iam.roles r WHERE r.scope_type = 'organization' AND r.role_key = 'owner'
`, organizationID, ownerID); err != nil {
		t.Fatalf("grant owner role: %v", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (organization_id, user_id, status, joined_at)
VALUES ($1::uuid, $2::uuid, 'active', NOW())
`, organizationID, memberID); err != nil {
		t.Fatalf("create member organization membership: %v", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO iam.role_bindings (organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id)
SELECT $1::uuid, NULL, $2::uuid, 'organization', r.id, $3::uuid
FROM iam.roles r WHERE r.scope_type = 'organization' AND r.role_key = 'member'
`, organizationID, memberID, ownerID); err != nil {
		t.Fatalf("grant member role: %v", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (organization_id, user_id, status, joined_at)
VALUES ($1::uuid, $2::uuid, 'active', NOW())
`, organizationID, newProjectMemberID); err != nil {
		t.Fatalf("create new project member organization membership: %v", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO iam.role_bindings (organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id)
SELECT $1::uuid, NULL, $2::uuid, 'organization', r.id, $3::uuid
FROM iam.roles r WHERE r.scope_type = 'organization' AND r.role_key = 'member'
`, organizationID, newProjectMemberID, ownerID); err != nil {
		t.Fatalf("grant new project member organization role: %v", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, ownerID, organizationID); err != nil {
		t.Fatalf("set owner tenant context: %v", err)
	}
	if err := tx.QueryRow(ctx, `
INSERT INTO tenancy.projects (organization_id, name, slug, created_by_user_id)
VALUES ($1::uuid, 'Membership Project', $2, $3::uuid) RETURNING id::text
`, organizationID, "membership-project-"+suffix, ownerID).Scan(&projectID); err != nil {
		t.Fatalf("create project: %v", err)
	}
	// Bootstrap the project creator's membership and admin binding first.
	if _, err := tx.Exec(ctx, `
INSERT INTO tenancy.project_memberships (organization_id, project_id, user_id, status)
VALUES ($1::uuid, $2::uuid, $3::uuid, 'active')
`, organizationID, projectID, ownerID); err != nil {
		t.Fatalf("create project owner membership: %v", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO iam.role_bindings (organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id)
SELECT $1::uuid, $2::uuid, $3::uuid, 'project', r.id, $3::uuid
FROM iam.roles r WHERE r.scope_type = 'project' AND r.role_key = 'admin'
`, organizationID, projectID, ownerID); err != nil {
		t.Fatalf("grant project admin role: %v", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO tenancy.project_memberships (organization_id, project_id, user_id, status)
VALUES ($1::uuid, $2::uuid, $3::uuid, 'active')
`, organizationID, projectID, memberID); err != nil {
		t.Fatalf("create project member membership: %v", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO iam.role_bindings (organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id)
SELECT $1::uuid, $2::uuid, $3::uuid, 'project', r.id, $4::uuid
FROM iam.roles r WHERE r.scope_type = 'project' AND r.role_key = 'developer'
`, organizationID, projectID, memberID, ownerID); err != nil {
		t.Fatalf("grant project developer role: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit fixtures: %v", err)
	}
	// Audit events are immutable historical records and intentionally remain
	// after these temporary identity/tenant fixtures are removed.
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		cleanupTx, err := dbscope.BeginTenantTx(cleanupCtx, pool, ownerID, organizationID)
		if err != nil {
			t.Errorf("begin scoped project cleanup: %v", err)
			return
		}
		if _, err := cleanupTx.Exec(cleanupCtx, `DELETE FROM tenancy.projects WHERE organization_id = $1::uuid`, organizationID); err != nil {
			_ = cleanupTx.Rollback(cleanupCtx)
			t.Errorf("delete membership fixture projects: %v", err)
			return
		}
		if err := cleanupTx.Commit(cleanupCtx); err != nil {
			t.Errorf("commit scoped project cleanup: %v", err)
			return
		}
		cleanup := []struct {
			query string
			args  []any
		}{
			{`DELETE FROM iam.role_bindings WHERE organization_id = $1::uuid`, []any{organizationID}},
			{`DELETE FROM tenancy.project_memberships WHERE organization_id = $1::uuid`, []any{organizationID}},
			{`DELETE FROM tenancy.organization_memberships WHERE organization_id = $1::uuid`, []any{organizationID}},
			{`DELETE FROM tenancy.organizations WHERE id = $1::uuid`, []any{organizationID}},
			{`DELETE FROM identity.users WHERE id = $1::uuid OR id = $2::uuid OR id = $3::uuid`, []any{ownerID, memberID, newProjectMemberID}},
		}
		for _, item := range cleanup {
			if _, err := cleanupPool.Exec(cleanupCtx, item.query, item.args...); err != nil {
				t.Errorf("cleanup membership integration fixture: %v", err)
				return
			}
		}
	})

	repo := NewRepository(pool)

	projectPage, err := repo.ListProjectMembers(ctx, ownerID, organizationID, projectID, 50, "")
	if err != nil {
		t.Fatalf("list project members: %v", err)
	}
	if len(projectPage.Items) != 2 {
		t.Fatalf("project member count = %d, want 2", len(projectPage.Items))
	}
	var originalProjectJoin time.Time
	for _, item := range projectPage.Items {
		if item.UserID == memberID {
			originalProjectJoin = item.JoinedAt
		}
	}
	if originalProjectJoin.IsZero() {
		t.Fatal("project member list did not include joined_at")
	}
	projectMember, err := repo.ChangeProjectMemberRole(ctx, ownerID, organizationID, projectID, memberID, "viewer")
	if err != nil {
		t.Fatalf("change project member role: %v", err)
	}
	if projectMember.Status != "active" || len(projectMember.Roles) != 1 || projectMember.Roles[0] != "viewer" {
		t.Fatalf("unexpected project role change result: %+v", projectMember)
	}
	if _, err := repo.AddProjectMember(ctx, ownerID, organizationID, projectID, ownerID, "developer"); !errors.Is(err, ErrConflict) {
		t.Fatalf("adding project creator with non-admin role error = %v, want ErrConflict", err)
	}
	if _, err := repo.ChangeProjectMemberRole(ctx, ownerID, organizationID, projectID, ownerID, "developer"); !errors.Is(err, ErrConflict) {
		t.Fatalf("changing project creator role error = %v, want ErrConflict", err)
	}
	if _, err := repo.SetProjectMemberStatus(ctx, ownerID, organizationID, projectID, ownerID, "removed"); !errors.Is(err, ErrConflict) {
		t.Fatalf("removing project creator error = %v, want ErrConflict", err)
	}
	projectMember, err = repo.SetProjectMemberStatus(ctx, ownerID, organizationID, projectID, memberID, "suspended")
	if err != nil || projectMember.Status != "suspended" {
		t.Fatalf("suspend project member: member=%+v error=%v", projectMember, err)
	}
	projectMember, err = repo.SetProjectMemberStatus(ctx, ownerID, organizationID, projectID, memberID, "active")
	if err != nil || projectMember.Status != "active" {
		t.Fatalf("reactivate project member: member=%+v error=%v", projectMember, err)
	}
	projectMember, err = repo.SetProjectMemberStatus(ctx, ownerID, organizationID, projectID, memberID, "removed")
	if err != nil || projectMember.Status != "removed" || len(projectMember.Roles) != 0 {
		t.Fatalf("remove project member: member=%+v error=%v", projectMember, err)
	}
	projectMember, err = repo.AddProjectMember(ctx, ownerID, organizationID, projectID, memberID, "developer")
	if err != nil || projectMember.Status != "active" || len(projectMember.Roles) != 1 || projectMember.Roles[0] != "developer" {
		t.Fatalf("re-add project member: member=%+v error=%v", projectMember, err)
	}
	if !projectMember.JoinedAt.After(originalProjectJoin) {
		t.Fatalf("rejoined_at = %s, want later than original join %s", projectMember.JoinedAt, originalProjectJoin)
	}
	projectMember, err = repo.SetProjectMemberStatus(ctx, ownerID, organizationID, projectID, memberID, "removed")
	if err != nil || projectMember.Status != "removed" {
		t.Fatalf("final project member removal: member=%+v error=%v", projectMember, err)
	}
	newProjectMember, err := repo.AddProjectMember(ctx, ownerID, organizationID, projectID, newProjectMemberID, "viewer")
	if err != nil || newProjectMember.Status != "active" || len(newProjectMember.Roles) != 1 || newProjectMember.Roles[0] != "viewer" {
		t.Fatalf("add first-time project member: member=%+v error=%v", newProjectMember, err)
	}
	var projectAuditCount int
	if err := cleanupPool.QueryRow(ctx, `
SELECT COUNT(*) FROM audit.events
WHERE organization_id = $1::uuid AND target_user_id = $2::uuid
  AND action LIKE 'project.member.%'
`, organizationID, memberID).Scan(&projectAuditCount); err != nil {
		t.Fatal(err)
	}
	if projectAuditCount < 5 {
		t.Fatalf("project membership audit event count = %d, want at least 5", projectAuditCount)
	}

	page, err := repo.ListOrganizationMembers(ctx, ownerID, organizationID, 50, "")
	if err != nil {
		t.Fatalf("list members: %v", err)
	}
	if len(page.Items) != 3 {
		t.Fatalf("member count = %d, want 3", len(page.Items))
	}
	rootFound := false
	for _, listedMember := range page.Items {
		if listedMember.UserID == ownerID {
			rootFound = listedMember.IsRootUser
		} else if listedMember.IsRootUser {
			t.Fatalf("non-root member %s was marked as the Account root", listedMember.UserID)
		}
	}
	if !rootFound {
		t.Fatal("organization creator was not reported as the Account root")
	}

	member, err := repo.ChangeOrganizationMemberRole(ctx, ownerID, organizationID, memberID, "billing_admin")
	if err != nil {
		t.Fatalf("change member role: %v", err)
	}
	if member.Status != "active" || len(member.Roles) != 1 || member.Roles[0] != "billing_admin" {
		t.Fatalf("unexpected role change result: %+v", member)
	}

	if _, err := repo.SetOrganizationMemberStatus(ctx, ownerID, organizationID, ownerID, "suspended"); !errors.Is(err, ErrConflict) {
		t.Fatalf("suspending original owner error = %v, want ErrConflict", err)
	}
	if _, err := repo.SetOrganizationMemberStatus(ctx, ownerID, organizationID, ownerID, "removed"); !errors.Is(err, ErrConflict) {
		t.Fatalf("removing original owner error = %v, want ErrConflict", err)
	}
	if _, err := repo.ChangeOrganizationMemberRole(ctx, ownerID, organizationID, ownerID, "member"); !errors.Is(err, ErrConflict) {
		t.Fatalf("changing original owner role error = %v, want ErrConflict", err)
	}

	member, err = repo.SetOrganizationMemberStatus(ctx, ownerID, organizationID, memberID, "suspended")
	if err != nil || member.Status != "suspended" {
		t.Fatalf("suspend member: member=%+v error=%v", member, err)
	}
	member, err = repo.SetOrganizationMemberStatus(ctx, ownerID, organizationID, memberID, "active")
	if err != nil || member.Status != "active" {
		t.Fatalf("reactivate member: member=%+v error=%v", member, err)
	}
	member, err = repo.SetOrganizationMemberStatus(ctx, ownerID, organizationID, memberID, "removed")
	if err != nil || member.Status != "removed" {
		t.Fatalf("remove member: member=%+v error=%v", member, err)
	}
	var projectStatus string
	if err := cleanupPool.QueryRow(ctx, `SELECT status FROM tenancy.project_memberships WHERE organization_id = $1::uuid AND project_id = $2::uuid AND user_id = $3::uuid`, organizationID, projectID, memberID).Scan(&projectStatus); err != nil {
		t.Fatal(err)
	}
	if projectStatus != "removed" {
		t.Fatalf("project membership status = %q, want removed", projectStatus)
	}
	if _, err := repo.AddProjectMember(ctx, ownerID, organizationID, projectID, memberID, "developer"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("adding a user with removed parent organization membership error = %v, want ErrNotFound", err)
	}
	var roleCount int
	if err := cleanupPool.QueryRow(ctx, `SELECT COUNT(*) FROM iam.role_bindings WHERE organization_id = $1::uuid AND user_id = $2::uuid`, organizationID, memberID).Scan(&roleCount); err != nil {
		t.Fatal(err)
	}
	if roleCount != 0 {
		t.Fatalf("removed member still has %d role bindings", roleCount)
	}
	var auditCount int
	if err := cleanupPool.QueryRow(ctx, `
SELECT COUNT(*) FROM audit.events
WHERE organization_id = $1::uuid AND target_user_id = $2::uuid
  AND action LIKE 'organization.member.%'
`, organizationID, memberID).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 4 {
		t.Fatalf("audit event count = %d, want 4 (role change, suspend, reactivate, remove)", auditCount)
	}
	if _, err := pool.Exec(ctx, `UPDATE audit.events SET metadata = metadata WHERE organization_id = $1::uuid AND target_user_id = $2::uuid`, organizationID, memberID); err == nil {
		t.Fatal("audit event UPDATE unexpectedly succeeded; audit table must be append-only")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM audit.events WHERE organization_id = $1::uuid AND target_user_id = $2::uuid`, organizationID, memberID); err == nil {
		t.Fatal("audit event DELETE unexpectedly succeeded; audit table must be append-only")
	}
}
