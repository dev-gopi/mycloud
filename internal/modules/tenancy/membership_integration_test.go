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

func TestOrganizationMembershipManagementIntegration(t *testing.T) {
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
	ownerEmail := "owner-" + suffix + "@example.test"
	memberEmail := "member-" + suffix + "@example.test"

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var ownerID, memberID, organizationID, projectID string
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
			{`DELETE FROM identity.users WHERE id = $1::uuid OR id = $2::uuid`, []any{ownerID, memberID}},
		}
		for _, item := range cleanup {
			if _, err := cleanupPool.Exec(cleanupCtx, item.query, item.args...); err != nil {
				t.Errorf("cleanup membership integration fixture: %v", err)
				return
			}
		}
	})

	repo := NewRepository(pool)
	page, err := repo.ListOrganizationMembers(ctx, ownerID, organizationID, 50, "")
	if err != nil {
		t.Fatalf("list members: %v", err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("member count = %d, want 2", len(page.Items))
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
