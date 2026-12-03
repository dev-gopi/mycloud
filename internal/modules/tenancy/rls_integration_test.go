package tenancy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
	"github.com/jackc/pgx/v5/pgconn"
)

// TestProjectRLSIsolationIntegration verifies that tenancy.projects is protected
// by forced RLS and that transaction-local identity does not leak through pgxpool.
func TestProjectRLSIsolationIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	pool, cleanupPool := openTenancyIntegrationPools(t, ctx)

	suffixBytes := make([]byte, 8)
	if _, err := rand.Read(suffixBytes); err != nil {
		t.Fatal(err)
	}
	suffix := hex.EncodeToString(suffixBytes)
	issuer := "https://rls-test.invalid"

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userA, userB, orgA, orgB, projectA, projectB string
	if err := tx.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'RLS Tenant A') RETURNING id::text
`, issuer, "tenant-a-"+suffix, "tenant-a-"+suffix+"@example.test").Scan(&userA); err != nil {
		t.Fatalf("create tenant A user: %v", err)
	}
	if err := tx.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'RLS Tenant B') RETURNING id::text
`, issuer, "tenant-b-"+suffix, "tenant-b-"+suffix+"@example.test").Scan(&userB); err != nil {
		t.Fatalf("create tenant B user: %v", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, userA, ""); err != nil {
		t.Fatalf("set tenant A organization creator context: %v", err)
	}
	if err := tx.QueryRow(ctx, `
INSERT INTO tenancy.organizations (name, slug, created_by_user_id)
VALUES ($1, $2, $3::uuid) RETURNING id::text
`, "RLS Tenant A "+suffix, "rls-a-"+suffix, userA).Scan(&orgA); err != nil {
		t.Fatalf("create tenant A organization: %v", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, userB, ""); err != nil {
		t.Fatalf("set tenant B organization creator context: %v", err)
	}
	if err := tx.QueryRow(ctx, `
INSERT INTO tenancy.organizations (name, slug, created_by_user_id)
VALUES ($1, $2, $3::uuid) RETURNING id::text
`, "RLS Tenant B "+suffix, "rls-b-"+suffix, userB).Scan(&orgB); err != nil {
		t.Fatalf("create tenant B organization: %v", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, userA, orgA); err != nil {
		t.Fatalf("set tenant A fixture context: %v", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (organization_id, user_id, status, joined_at)
VALUES ($1::uuid, $2::uuid, 'active', NOW())
`, orgA, userA); err != nil {
		t.Fatalf("create tenant A membership: %v", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO iam.role_bindings (organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id)
SELECT $1::uuid, NULL, $2::uuid, 'organization', r.id, $2::uuid
FROM iam.roles r WHERE r.scope_type = 'organization' AND r.role_key = 'owner'
`, orgA, userA); err != nil {
		t.Fatalf("grant tenant A owner role: %v", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, userB, orgB); err != nil {
		t.Fatalf("set tenant B fixture context: %v", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (organization_id, user_id, status, joined_at)
VALUES ($1::uuid, $2::uuid, 'active', NOW())
`, orgB, userB); err != nil {
		t.Fatalf("create tenant B membership: %v", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO iam.role_bindings (organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id)
SELECT $1::uuid, NULL, $2::uuid, 'organization', r.id, $2::uuid
FROM iam.roles r WHERE r.scope_type = 'organization' AND r.role_key = 'owner'
`, orgB, userB); err != nil {
		t.Fatalf("grant tenant B owner role: %v", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, userA, orgA); err != nil {
		t.Fatalf("set tenant A fixture context: %v", err)
	}
	if err := tx.QueryRow(ctx, `
INSERT INTO tenancy.projects (organization_id, name, slug, created_by_user_id)
VALUES ($1::uuid, 'Tenant A Project', $2, $3::uuid) RETURNING id::text
`, orgA, "rls-project-a-"+suffix, userA).Scan(&projectA); err != nil {
		t.Fatalf("create tenant A project under RLS: %v", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, userB, orgB); err != nil {
		t.Fatalf("set tenant B fixture context: %v", err)
	}
	if err := tx.QueryRow(ctx, `
INSERT INTO tenancy.projects (organization_id, name, slug, created_by_user_id)
VALUES ($1::uuid, 'Tenant B Project', $2, $3::uuid) RETURNING id::text
`, orgB, "rls-project-b-"+suffix, userB).Scan(&projectB); err != nil {
		t.Fatalf("create tenant B project under RLS: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit RLS fixtures: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cleanupCancel()
		for _, tenant := range []struct{ userID, organizationID string }{{userA, orgA}, {userB, orgB}} {
			cleanupTx, err := dbscope.BeginTenantTx(cleanupCtx, pool, tenant.userID, tenant.organizationID)
			if err != nil {
				t.Errorf("begin RLS project cleanup: %v", err)
				return
			}
			if _, err := cleanupTx.Exec(cleanupCtx, `DELETE FROM tenancy.projects WHERE organization_id = $1::uuid`, tenant.organizationID); err != nil {
				_ = cleanupTx.Rollback(cleanupCtx)
				t.Errorf("delete RLS project fixture: %v", err)
				return
			}
			if err := cleanupTx.Commit(cleanupCtx); err != nil {
				t.Errorf("commit RLS project cleanup: %v", err)
				return
			}
		}
		for _, statement := range []struct {
			query string
			args  []any
		}{
			{`DELETE FROM iam.role_bindings WHERE organization_id = $1::uuid OR organization_id = $2::uuid`, []any{orgA, orgB}},
			{`DELETE FROM tenancy.organization_memberships WHERE organization_id = $1::uuid OR organization_id = $2::uuid`, []any{orgA, orgB}},
			{`DELETE FROM tenancy.organizations WHERE id = $1::uuid OR id = $2::uuid`, []any{orgA, orgB}},
			{`DELETE FROM identity.users WHERE id = $1::uuid OR id = $2::uuid`, []any{userA, userB}},
		} {
			if _, err := cleanupPool.Exec(cleanupCtx, statement.query, statement.args...); err != nil {
				t.Errorf("cleanup RLS fixture: %v", err)
				return
			}
		}
	})

	// Without transaction-local identity, RLS must expose no tenant project rows.
	var visibleWithoutContext int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM tenancy.projects WHERE id IN ($1::uuid, $2::uuid)`, projectA, projectB).Scan(&visibleWithoutContext); err != nil {
		t.Fatalf("query projects without tenant context: %v", err)
	}
	if visibleWithoutContext != 0 {
		t.Fatalf("visible projects without tenant context = %d, want 0", visibleWithoutContext)
	}

	assertVisible := func(userID, organizationID, visibleProjectID, hiddenProjectID string) {
		t.Helper()
		scopedTx, err := dbscope.BeginTenantTx(ctx, pool, userID, organizationID)
		if err != nil {
			t.Fatalf("begin scoped read: %v", err)
		}
		defer func() { _ = scopedTx.Rollback(ctx) }()
		var visible, hidden bool
		if err := scopedTx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenancy.projects WHERE id=$1::uuid)`, visibleProjectID).Scan(&visible); err != nil {
			t.Fatalf("read visible project: %v", err)
		}
		if err := scopedTx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenancy.projects WHERE id=$1::uuid)`, hiddenProjectID).Scan(&hidden); err != nil {
			t.Fatalf("read hidden project: %v", err)
		}
		if !visible || hidden {
			t.Fatalf("RLS visibility: visible=%v hidden=%v, want true/false", visible, hidden)
		}
		if err := scopedTx.Commit(ctx); err != nil {
			t.Fatalf("commit scoped read: %v", err)
		}
	}
	assertVisible(userA, orgA, projectA, projectB)
	assertVisible(userB, orgB, projectB, projectA)

	// A mismatched organization hint cannot grant access: the policy derives
	// visibility from the authenticated user and the row's organization.
	mismatchTx, err := dbscope.BeginTenantTx(ctx, pool, userA, orgB)
	if err != nil {
		t.Fatal(err)
	}
	var seesOther bool
	if err := mismatchTx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenancy.projects WHERE id=$1::uuid)`, projectB).Scan(&seesOther); err != nil {
		t.Fatalf("query project with mismatched organization hint: %v", err)
	}
	_ = mismatchTx.Rollback(ctx)
	if seesOther {
		t.Fatal("tenant A saw tenant B project with mismatched organization hint")
	}

	// INSERT policy rejects an authenticated user attempting to create in an
	// organization where that user has no active membership and permission.
	insertTx, err := dbscope.BeginTenantTx(ctx, pool, userA, orgA)
	if err != nil {
		t.Fatal(err)
	}
	_, insertErr := insertTx.Exec(ctx, `
INSERT INTO tenancy.projects (organization_id, name, slug, created_by_user_id)
VALUES ($1::uuid, 'Cross Tenant Attempt', $2, $3::uuid)
`, orgB, "cross-tenant-"+suffix, userA)
	_ = insertTx.Rollback(ctx)
	var pgErr *pgconn.PgError
	if !errors.As(insertErr, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("cross-tenant INSERT error = %v, want SQLSTATE 42501", insertErr)
	}

	// SET LOCAL state must not leak when a pooled connection is reused.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	connTx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := dbscope.SetTenantContext(ctx, connTx, userA, orgA); err != nil {
		t.Fatal(err)
	}
	var countInTransaction int
	if err := connTx.QueryRow(ctx, `SELECT COUNT(*) FROM tenancy.projects`).Scan(&countInTransaction); err != nil {
		t.Fatal(err)
	}
	if countInTransaction != 1 {
		t.Fatalf("tenant-scoped row count = %d, want 1", countInTransaction)
	}
	if err := connTx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var countAfterCommit int
	if err := conn.QueryRow(ctx, `SELECT COUNT(*) FROM tenancy.projects`).Scan(&countAfterCommit); err != nil {
		t.Fatal(err)
	}
	if countAfterCommit != 0 {
		t.Fatalf("pooled connection retained tenant context: visible rows=%d, want 0", countAfterCommit)
	}
}
