package tenancy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestTenantRLSPhase148Integration verifies organization, membership,
// invitation, IAM binding and audit isolation using the real API/owner roles.
func TestTenantRLSPhase148Integration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	apiPool, cleanupPool := openTenancyIntegrationPools(t, ctx)
	workerURL := os.Getenv("MYCLOUD_TEST_WORKER_DATABASE_URL")
	if workerURL == "" {
		t.Fatal("MYCLOUD_TEST_WORKER_DATABASE_URL is required for worker RLS verification")
	}
	workerPool, err := pgxpool.New(ctx, workerURL)
	if err != nil {
		t.Fatalf("create worker PostgreSQL pool: %v", err)
	}
	t.Cleanup(workerPool.Close)
	if err := workerPool.Ping(ctx); err != nil {
		t.Fatalf("ping worker PostgreSQL: %v", err)
	}
	var workerSession, workerCurrent string
	if err := workerPool.QueryRow(ctx, `SELECT session_user::text, current_user::text`).Scan(&workerSession, &workerCurrent); err != nil {
		t.Fatalf("inspect worker PostgreSQL identity: %v", err)
	}
	if workerSession != "mycloud_worker" || workerCurrent != "mycloud_worker" {
		t.Fatalf("unexpected worker identity: session=%q current=%q", workerSession, workerCurrent)
	}

	suffixBytes := make([]byte, 8)
	if _, err := rand.Read(suffixBytes); err != nil {
		t.Fatal(err)
	}
	suffix := hex.EncodeToString(suffixBytes)
	issuer := "https://phase-148-rls-test.invalid"

	fixtureTx, err := cleanupPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fixtureTx.Rollback(ctx) }()

	var ownerA, ownerB, adminA, memberA, invitee, wrongInvitee, unverifiedInvitee string
	var orgA, orgB string
	inviteeEmail := "phase148-invitee-" + suffix + "@example.test"
	adminEmail := "phase148-admin-" + suffix + "@example.test"
	memberEmail := "phase148-member-" + suffix + "@example.test"

	insertUser := func(subject, email, name string, verified bool) string {
		t.Helper()
		var id string
		err := fixtureTx.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, $4, $5)
RETURNING id::text
`, issuer, subject, email, verified, name).Scan(&id)
		if err != nil {
			t.Fatalf("create identity %s: %v", subject, err)
		}
		return id
	}
	ownerA = insertUser("owner-a-"+suffix, "phase148-owner-a-"+suffix+"@example.test", "Phase 1.4.8 Owner A", true)
	ownerB = insertUser("owner-b-"+suffix, "phase148-owner-b-"+suffix+"@example.test", "Phase 1.4.8 Owner B", true)
	adminA = insertUser("admin-a-"+suffix, adminEmail, "Phase 1.4.8 Admin A", true)
	memberA = insertUser("member-a-"+suffix, memberEmail, "Phase 1.4.8 Member A", true)
	invitee = insertUser("invitee-"+suffix, inviteeEmail, "Phase 1.4.8 Invitee", true)
	wrongInvitee = insertUser("wrong-invitee-"+suffix, "wrong-"+suffix+"@example.test", "Wrong Email Identity", true)
	unverifiedInvitee = insertUser("unverified-invitee-"+suffix, inviteeEmail, "Unverified Duplicate Identity", false)

	if err := fixtureTx.QueryRow(ctx, `
INSERT INTO tenancy.organizations (name, slug, created_by_user_id)
VALUES ($1, $2, $3::uuid) RETURNING id::text
`, "Phase 1.4.8 Tenant A "+suffix, "phase148-a-"+suffix, ownerA).Scan(&orgA); err != nil {
		t.Fatalf("create tenant A: %v", err)
	}
	if err := fixtureTx.QueryRow(ctx, `
INSERT INTO tenancy.organizations (name, slug, created_by_user_id)
VALUES ($1, $2, $3::uuid) RETURNING id::text
`, "Phase 1.4.8 Tenant B "+suffix, "phase148-b-"+suffix, ownerB).Scan(&orgB); err != nil {
		t.Fatalf("create tenant B: %v", err)
	}
	if _, err := fixtureTx.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (organization_id, user_id, status, joined_at)
VALUES ($1::uuid, $2::uuid, 'active', NOW()),
       ($3::uuid, $4::uuid, 'active', NOW()),
       ($1::uuid, $5::uuid, 'active', NOW()),
       ($1::uuid, $6::uuid, 'active', NOW())
`, orgA, ownerA, orgB, ownerB, adminA, memberA); err != nil {
		t.Fatalf("create owner memberships: %v", err)
	}
	for _, binding := range []struct{ org, user, role string }{
		{orgA, ownerA, "owner"},
		{orgB, ownerB, "owner"},
		{orgA, adminA, "admin"},
	} {
		command, err := fixtureTx.Exec(ctx, `
INSERT INTO iam.role_bindings (
    organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id
)
SELECT $1::uuid, NULL, $2::uuid, 'organization', r.id, $2::uuid
FROM iam.roles r
WHERE r.scope_type = 'organization' AND r.role_key = $3
`, binding.org, binding.user, binding.role)
		if err != nil || command.RowsAffected() != 1 {
			t.Fatalf("grant organization owner role: rows=%d err=%v", command.RowsAffected(), err)
		}
	}
	if err := fixtureTx.Commit(ctx); err != nil {
		t.Fatalf("commit tenant fixtures: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		for _, item := range []struct {
			query string
			args  []any
		}{
			{`DELETE FROM tenancy.invitations WHERE organization_id IN ($1::uuid, $2::uuid)`, []any{orgA, orgB}},
			{`DELETE FROM iam.role_bindings WHERE organization_id IN ($1::uuid, $2::uuid)`, []any{orgA, orgB}},
			{`DELETE FROM tenancy.projects WHERE organization_id IN ($1::uuid, $2::uuid)`, []any{orgA, orgB}},
			{`DELETE FROM tenancy.project_memberships WHERE organization_id IN ($1::uuid, $2::uuid)`, []any{orgA, orgB}},
			{`DELETE FROM tenancy.organization_memberships WHERE organization_id IN ($1::uuid, $2::uuid)`, []any{orgA, orgB}},
			{`DELETE FROM tenancy.organizations WHERE id IN ($1::uuid, $2::uuid)`, []any{orgA, orgB}},
			{`DELETE FROM identity.users WHERE id = $1::uuid OR id = $2::uuid OR id = $3::uuid OR id = $4::uuid OR id = $5::uuid OR id = $6::uuid OR id = $7::uuid`, []any{ownerA, ownerB, adminA, memberA, invitee, wrongInvitee, unverifiedInvitee}},
		} {
			if _, err := cleanupPool.Exec(cleanupCtx, item.query, item.args...); err != nil {
				t.Errorf("cleanup Phase 1.4.8 fixture: %v", err)
				return
			}
		}
	})

	repo := NewRepository(apiPool)
	projectA, err := repo.CreateProject(ctx, ownerA, orgA, "Phase 1.4.8 Project A", "phase148-project-a-"+suffix)
	if err != nil {
		t.Fatalf("create tenant A project through RLS: %v", err)
	}
	projectB, err := repo.CreateProject(ctx, ownerB, orgB, "Phase 1.4.8 Project B", "phase148-project-b-"+suffix)
	if err != nil {
		t.Fatalf("create tenant B project through RLS: %v", err)
	}
	_, tokenHash, err := GenerateInvitationToken()
	if err != nil {
		t.Fatal(err)
	}
	invitation, err := repo.CreateInvitation(ctx, CreateInvitationParams{
		OrganizationID:  orgA,
		InvitedByUserID: ownerA,
		Email:           inviteeEmail,
		RoleKey:         "member",
		TokenHash:       tokenHash,
		ExpiresAt:       time.Now().UTC().Add(DefaultInvitationTTL),
	})
	if err != nil {
		t.Fatalf("create invitation through RLS: %v", err)
	}

	// The worker can evaluate the narrow invitation predicate but cannot read
	// the protected tenant tables directly.
	var currentInvitation bool
	if err := workerPool.QueryRow(ctx, `
SELECT app_private.is_current_invitation($1::uuid, $2::uuid, $3, $4)
`, invitation.ID, orgA, inviteeEmail, tokenHash).Scan(&currentInvitation); err != nil {
		t.Fatalf("worker invitation validation helper: %v", err)
	}
	if !currentInvitation {
		t.Fatal("worker invitation validation helper returned false for the current invitation")
	}
	wrongHash := append([]byte(nil), tokenHash...)
	wrongHash[0] ^= 0xff
	if err := workerPool.QueryRow(ctx, `
SELECT app_private.is_current_invitation($1::uuid, $2::uuid, $3, $4)
`, invitation.ID, orgA, inviteeEmail, wrongHash).Scan(&currentInvitation); err != nil {
		t.Fatalf("worker invalid-token predicate: %v", err)
	}
	if currentInvitation {
		t.Fatal("worker invitation predicate accepted an incorrect token hash")
	}
	for _, protectedQuery := range []struct {
		name  string
		query string
	}{
		{"invitations", `SELECT id FROM tenancy.invitations WHERE id = $1::uuid`},
		{"organizations", `SELECT id FROM tenancy.organizations WHERE id = $1::uuid`},
	} {
		if _, err := workerPool.Exec(ctx, protectedQuery.query, invitation.ID); err == nil {
			t.Fatalf("worker unexpectedly SELECTed protected %s table", protectedQuery.name)
		} else {
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
				t.Fatalf("worker direct %s SELECT error = %v, want SQLSTATE 42501", protectedQuery.name, err)
			}
		}
	}

	// No GUC context must fail closed for every protected tenant table.
	for _, item := range []struct {
		name  string
		query string
		args  []any
	}{
		{"organizations", `SELECT COUNT(*) FROM tenancy.organizations WHERE id IN ($1::uuid, $2::uuid)`, []any{orgA, orgB}},
		{"organization memberships", `SELECT COUNT(*) FROM tenancy.organization_memberships WHERE organization_id IN ($1::uuid, $2::uuid)`, []any{orgA, orgB}},
		{"project memberships", `SELECT COUNT(*) FROM tenancy.project_memberships WHERE organization_id IN ($1::uuid, $2::uuid)`, []any{orgA, orgB}},
		{"invitations", `SELECT COUNT(*) FROM tenancy.invitations WHERE organization_id IN ($1::uuid, $2::uuid)`, []any{orgA, orgB}},
		{"role bindings", `SELECT COUNT(*) FROM iam.role_bindings WHERE organization_id IN ($1::uuid, $2::uuid)`, []any{orgA, orgB}},
		{"audit events", `SELECT COUNT(*) FROM audit.events WHERE organization_id IN ($1::uuid, $2::uuid)`, []any{orgA, orgB}},
	} {
		var count int
		if err := apiPool.QueryRow(ctx, item.query, item.args...).Scan(&count); err != nil {
			t.Fatalf("query %s without tenant context: %v", item.name, err)
		}
		if count != 0 {
			t.Fatalf("%s visible without tenant context: %d rows, want 0", item.name, count)
		}
	}

	// Tenant A sees only its own organization, memberships, project membership,
	// invitation and IAM bindings. Tenant B's matching IDs remain invisible.
	tenantTx, err := dbscope.BeginTenantTx(ctx, apiPool, ownerA, orgA)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tenantTx.Rollback(ctx) }()
	for _, item := range []struct {
		name  string
		query string
		args  []any
		want  int
	}{
		{"own organization", `SELECT COUNT(*) FROM tenancy.organizations WHERE id = $1::uuid`, []any{orgA}, 1},
		{"foreign organization", `SELECT COUNT(*) FROM tenancy.organizations WHERE id = $1::uuid`, []any{orgB}, 0},
		{"own organization memberships", `SELECT COUNT(*) FROM tenancy.organization_memberships WHERE organization_id = $1::uuid`, []any{orgA}, 3},
		{"foreign organization membership", `SELECT COUNT(*) FROM tenancy.organization_memberships WHERE organization_id = $1::uuid`, []any{orgB}, 0},
		{"own project membership", `SELECT COUNT(*) FROM tenancy.project_memberships WHERE organization_id = $1::uuid AND project_id = $2::uuid`, []any{orgA, projectA.ID}, 1},
		{"foreign project membership", `SELECT COUNT(*) FROM tenancy.project_memberships WHERE organization_id = $1::uuid AND project_id = $2::uuid`, []any{orgB, projectB.ID}, 0},
		{"own invitation", `SELECT COUNT(*) FROM tenancy.invitations WHERE id = $1::uuid`, []any{invitation.ID}, 1},
		{"foreign invitation", `SELECT COUNT(*) FROM tenancy.invitations WHERE organization_id = $1::uuid`, []any{orgB}, 0},
		{"own IAM bindings", `SELECT COUNT(*) FROM iam.role_bindings WHERE organization_id = $1::uuid`, []any{orgA}, 3},
		{"foreign IAM bindings", `SELECT COUNT(*) FROM iam.role_bindings WHERE organization_id = $1::uuid`, []any{orgB}, 0},
	} {
		var count int
		if err := tenantTx.QueryRow(ctx, item.query, item.args...).Scan(&count); err != nil {
			t.Fatalf("read %s: %v", item.name, err)
		}
		if count != item.want {
			t.Fatalf("%s visible rows = %d, want %d", item.name, count, item.want)
		}
	}

	// Audit inserts require an authenticated actor and an organization manager;
	// the manager can read the event in the same scoped transaction.
	if _, err := tenantTx.Exec(ctx, `
INSERT INTO audit.events (organization_id, actor_user_id, target_user_id, action, metadata)
VALUES ($1::uuid, $2::uuid, $3::uuid, 'organization.member.role_changed', '{"source":"phase-1.4.8-rls-test"}'::jsonb)
`, orgA, ownerA, invitee); err != nil {
		t.Fatalf("insert tenant A audit event: %v", err)
	}
	var auditVisible int
	if err := tenantTx.QueryRow(ctx, `SELECT COUNT(*) FROM audit.events WHERE organization_id = $1::uuid`, orgA).Scan(&auditVisible); err != nil || auditVisible != 1 {
		t.Fatalf("read tenant A audit event: count=%d err=%v", auditVisible, err)
	}
	if err := tenantTx.Rollback(ctx); err != nil {
		t.Fatalf("rollback read-only audit/RLS fixture transaction: %v", err)
	}

	auditCrossTx, err := dbscope.BeginTenantTx(ctx, apiPool, ownerA, orgA)
	if err != nil {
		t.Fatal(err)
	}
	_, auditInsertErr := auditCrossTx.Exec(ctx, `
INSERT INTO audit.events (organization_id, actor_user_id, target_user_id, action, metadata)
VALUES ($1::uuid, $2::uuid, $2::uuid, 'organization.member.role_changed', '{}'::jsonb)
`, orgB, ownerA)
	_ = auditCrossTx.Rollback(ctx)
	assertRLSViolation(t, "cross-tenant audit INSERT", auditInsertErr)

	// Cross-tenant membership and role-binding INSERTs must fail at the database
	// boundary even when the API has ordinary INSERT privileges.
	crossTenantTx, err := dbscope.BeginTenantTx(ctx, apiPool, ownerA, orgA)
	if err != nil {
		t.Fatal(err)
	}
	_, err = crossTenantTx.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (organization_id, user_id, status, joined_at)
VALUES ($1::uuid, $2::uuid, 'active', NOW())
`, orgB, ownerA)
	_ = crossTenantTx.Rollback(ctx)
	assertRLSViolation(t, "cross-tenant organization membership INSERT", err)

	crossTenantTx, err = dbscope.BeginTenantTx(ctx, apiPool, ownerA, orgA)
	if err != nil {
		t.Fatal(err)
	}
	_, err = crossTenantTx.Exec(ctx, `
INSERT INTO iam.role_bindings (
    organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id
)
SELECT $1::uuid, NULL, $2::uuid, 'organization', r.id, $2::uuid
FROM iam.roles r WHERE r.scope_type = 'organization' AND r.role_key = 'owner'
`, orgB, ownerA)
	_ = crossTenantTx.Rollback(ctx)
	assertRLSViolation(t, "cross-tenant role binding INSERT", err)

	// Organization admins can manage ordinary role bindings, but cannot
	// promote a user to owner. Owner invitations are forbidden even for the
	// current owner; only owner may invite admin, and admin may invite member
	// or billing_admin.
	adminRoleTx, err := dbscope.BeginTenantTx(ctx, apiPool, adminA, orgA)
	if err != nil {
		t.Fatal(err)
	}
	_, ownerPromotionErr := adminRoleTx.Exec(ctx, `
INSERT INTO iam.role_bindings (
    organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id
)
SELECT $1::uuid, NULL, $2::uuid, 'organization', r.id, $3::uuid
FROM iam.roles r
WHERE r.scope_type = 'organization' AND r.role_key = 'owner'
`, orgA, memberA, adminA)
	_ = adminRoleTx.Rollback(ctx)
	assertRLSViolation(t, "admin owner-role promotion", ownerPromotionErr)

	adminInviteHash := make([]byte, 32)
	if _, err := rand.Read(adminInviteHash); err != nil {
		t.Fatal(err)
	}
	adminInviteTx, err := dbscope.BeginTenantTx(ctx, apiPool, adminA, orgA)
	if err != nil {
		t.Fatal(err)
	}
	_, adminInviteAdminErr := adminInviteTx.Exec(ctx, `
INSERT INTO tenancy.invitations (
    organization_id, email, role_id, scope_type, token_hash, status,
    invited_by_user_id, expires_at
)
SELECT $1::uuid, $2, r.id, 'organization', $3, 'pending', $4::uuid, NOW() + INTERVAL '1 day'
FROM iam.roles r
WHERE r.scope_type = 'organization' AND r.role_key = 'admin'
`, orgA, memberEmail, adminInviteHash, adminA)
	_ = adminInviteTx.Rollback(ctx)
	assertRLSViolation(t, "admin invitation of another admin", adminInviteAdminErr)

	ownerInviteHash := make([]byte, 32)
	if _, err := rand.Read(ownerInviteHash); err != nil {
		t.Fatal(err)
	}
	ownerInviteTx, err := dbscope.BeginTenantTx(ctx, apiPool, ownerA, orgA)
	if err != nil {
		t.Fatal(err)
	}
	_, ownerInviteOwnerErr := ownerInviteTx.Exec(ctx, `
INSERT INTO tenancy.invitations (
    organization_id, email, role_id, scope_type, token_hash, status,
    invited_by_user_id, expires_at
)
SELECT $1::uuid, $2, r.id, 'organization', $3, 'pending', $4::uuid, NOW() + INTERVAL '1 day'
FROM iam.roles r
WHERE r.scope_type = 'organization' AND r.role_key = 'owner'
`, orgA, memberEmail, ownerInviteHash, ownerA)
	_ = ownerInviteTx.Rollback(ctx)
	assertRLSViolation(t, "owner invitation of owner role", ownerInviteOwnerErr)

	// A valid invitation token may create the membership, but the role
	// binding must match the exact role on the invitation. Attempting to
	// substitute the organization owner role must fail closed.
	roleEscalationTx, err := dbscope.BeginTenantTx(ctx, apiPool, invitee, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := dbscope.SetInvitationTokenContext(ctx, roleEscalationTx, tokenHash); err != nil {
		_ = roleEscalationTx.Rollback(ctx)
		t.Fatal(err)
	}
	if _, err := roleEscalationTx.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (organization_id, user_id, status, joined_at)
VALUES ($1::uuid, $2::uuid, 'active', NOW())
`, orgA, invitee); err != nil {
		_ = roleEscalationTx.Rollback(ctx)
		t.Fatalf("create token-authorized invitee membership: %v", err)
	}
	_, escalationErr := roleEscalationTx.Exec(ctx, `
INSERT INTO iam.role_bindings (
    organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id
)
SELECT $1::uuid, NULL, $2::uuid, 'organization', r.id, $3::uuid
FROM iam.roles r
WHERE r.scope_type = 'organization' AND r.role_key = 'owner'
`, orgA, invitee, ownerA)
	_ = roleEscalationTx.Rollback(ctx)
	assertRLSViolation(t, "invitation role escalation", escalationErr)

	// Invitation access requires the token hash AND the current verified email.
	inviteeTx, err := dbscope.BeginTenantTx(ctx, apiPool, invitee, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := dbscope.SetInvitationTokenContext(ctx, inviteeTx, tokenHash); err != nil {
		_ = inviteeTx.Rollback(ctx)
		t.Fatal(err)
	}
	var invitationRecipientMatches bool
	if err := inviteeTx.QueryRow(ctx, `
SELECT app_private.matches_invitation_recipient_identity($1, $2)
`, inviteeEmail, tokenHash).Scan(&invitationRecipientMatches); err != nil {
		t.Fatalf("verify invitation recipient identity: %v", err)
	}
	if !invitationRecipientMatches {
		t.Fatal("matching verified invitee failed identity/token predicate")
	}
	var invitationVisible, orgVisible int
	if err := inviteeTx.QueryRow(ctx, `SELECT COUNT(*) FROM tenancy.invitations WHERE id = $1::uuid`, invitation.ID).Scan(&invitationVisible); err != nil {
		t.Fatalf("read token-backed invitation: %v", err)
	}
	if err := inviteeTx.QueryRow(ctx, `SELECT COUNT(*) FROM tenancy.organizations WHERE id = $1::uuid`, orgA).Scan(&orgVisible); err != nil {
		t.Fatalf("read invitation organization: %v", err)
	}
	if invitationVisible != 1 || orgVisible != 1 {
		t.Fatalf("verified invitee visibility: invitation=%d org=%d, want 1/1", invitationVisible, orgVisible)
	}
	if err := inviteeTx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	for _, identity := range []struct {
		name string
		id   string
	}{
		{"wrong verified email", wrongInvitee},
		{"unverified matching email", unverifiedInvitee},
	} {
		wrongTx, err := dbscope.BeginTenantTx(ctx, apiPool, identity.id, "")
		if err != nil {
			t.Fatal(err)
		}
		if err := dbscope.SetInvitationTokenContext(ctx, wrongTx, tokenHash); err != nil {
			_ = wrongTx.Rollback(ctx)
			t.Fatal(err)
		}
		var identityMatches bool
		if err := wrongTx.QueryRow(ctx, `
SELECT app_private.matches_invitation_recipient_identity($1, $2)
`, inviteeEmail, tokenHash).Scan(&identityMatches); err != nil {
			t.Fatalf("evaluate invitation identity for %s: %v", identity.name, err)
		}
		if identityMatches {
			t.Fatalf("invitation identity predicate accepted %s", identity.name)
		}
		var visible int
		if err := wrongTx.QueryRow(ctx, `SELECT COUNT(*) FROM tenancy.organizations WHERE id = $1::uuid`, orgA).Scan(&visible); err != nil {
			t.Fatalf("query organization with %s: %v", identity.name, err)
		}
		if visible != 0 {
			t.Fatalf("organization visible to %s with another identity's token", identity.name)
		}
		if err := wrongTx.QueryRow(ctx, `SELECT COUNT(*) FROM tenancy.invitations WHERE id = $1::uuid`, invitation.ID).Scan(&visible); err != nil {
			t.Fatalf("query invitation with %s: %v", identity.name, err)
		}
		if visible != 0 {
			t.Fatalf("invitation visible to %s with another identity's token", identity.name)
		}
		if err := wrongTx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}

	// Confirm every tenant table in this rollout is both RLS-enabled and forced.
	var protectedTableCount int
	if err := apiPool.QueryRow(ctx, `
SELECT COUNT(*)
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE (n.nspname, c.relname) IN (
    ('tenancy', 'organizations'),
    ('tenancy', 'organization_memberships'),
    ('tenancy', 'project_memberships'),
    ('tenancy', 'projects'),
    ('tenancy', 'invitations'),
    ('iam', 'role_bindings'),
    ('audit', 'events')
)
AND c.relrowsecurity AND c.relforcerowsecurity
`).Scan(&protectedTableCount); err != nil {
		t.Fatalf("inspect tenant RLS catalogue flags: %v", err)
	}
	if protectedTableCount != 7 {
		t.Fatalf("forced-RLS tables = %d, want 7", protectedTableCount)
	}

	// Confirm the database-level audit flags and privilege boundary themselves.
	var rlsEnabled, rlsForced bool
	if err := apiPool.QueryRow(ctx, `
SELECT c.relrowsecurity, c.relforcerowsecurity
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'audit' AND c.relname = 'events'
`).Scan(&rlsEnabled, &rlsForced); err != nil {
		t.Fatalf("inspect audit RLS flags: %v", err)
	}
	if !rlsEnabled || !rlsForced {
		t.Fatalf("audit RLS flags enabled=%v forced=%v, want true/true", rlsEnabled, rlsForced)
	}
	var apiCanUpdateAudit, apiCanDeleteAudit bool
	if err := apiPool.QueryRow(ctx, `
SELECT has_table_privilege(current_user, 'audit.events', 'UPDATE'),
       has_table_privilege(current_user, 'audit.events', 'DELETE')
`).Scan(&apiCanUpdateAudit, &apiCanDeleteAudit); err != nil {
		t.Fatalf("inspect audit privileges: %v", err)
	}
	if apiCanUpdateAudit || apiCanDeleteAudit {
		t.Fatalf("API can mutate append-only audit table: UPDATE=%v DELETE=%v", apiCanUpdateAudit, apiCanDeleteAudit)
	}
}

func assertRLSViolation(t *testing.T, operation string, err error) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("%s error = %v, want SQLSTATE 42501", operation, err)
	}
}
