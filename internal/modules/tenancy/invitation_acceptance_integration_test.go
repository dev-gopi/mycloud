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

func TestInvitationAcceptanceIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, cleanupPool := openTenancyIntegrationPools(t, ctx)

	suffixBytes := make([]byte, 8)
	if _, err := rand.Read(suffixBytes); err != nil {
		t.Fatal(err)
	}
	suffix := hex.EncodeToString(suffixBytes)
	issuer := "https://mycloud-acceptance-test.invalid"

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var ownerID, inviteeID, organizationID string
	if err := tx.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'Acceptance Test Owner') RETURNING id::text
`, issuer, "owner-"+suffix, "owner-"+suffix+"@example.test").Scan(&ownerID); err != nil {
		t.Fatalf("create owner fixture: %v", err)
	}
	inviteeEmail := "invitee-" + suffix + "@example.test"
	if err := tx.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'Acceptance Test Invitee') RETURNING id::text
`, issuer, "invitee-"+suffix, inviteeEmail).Scan(&inviteeID); err != nil {
		t.Fatalf("create invitee fixture: %v", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, ownerID, ""); err != nil {
		t.Fatalf("set organization creator context: %v", err)
	}
	if err := tx.QueryRow(ctx, `
INSERT INTO tenancy.organizations (name, slug, created_by_user_id)
VALUES ($1, $2, $3::uuid) RETURNING id::text
`, "Acceptance Test "+suffix, "acceptance-test-"+suffix, ownerID).Scan(&organizationID); err != nil {
		t.Fatalf("create organization fixture: %v", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, ownerID, organizationID); err != nil {
		t.Fatalf("set organization tenant context: %v", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (organization_id, user_id, status, joined_at)
VALUES ($1::uuid, $2::uuid, 'active', NOW())
`, organizationID, ownerID); err != nil {
		t.Fatalf("create owner membership: %v", err)
	}
	command, err := tx.Exec(ctx, `
INSERT INTO iam.role_bindings (organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id)
SELECT $1::uuid, NULL, $2::uuid, 'organization', id, $2::uuid
FROM iam.roles WHERE scope_type = 'organization' AND role_key = 'owner'
`, organizationID, ownerID)
	if err != nil || command.RowsAffected() != 1 {
		t.Fatalf("grant owner role: rows=%d err=%v", command.RowsAffected(), err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM tenancy.invitations WHERE organization_id = $1::uuid`, organizationID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM iam.role_bindings WHERE organization_id = $1::uuid`, organizationID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM tenancy.project_memberships WHERE organization_id = $1::uuid`, organizationID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM tenancy.organization_memberships WHERE organization_id = $1::uuid`, organizationID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM tenancy.organizations WHERE id = $1::uuid`, organizationID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM identity.users WHERE id = $1::uuid OR id = $2::uuid`, ownerID, inviteeID)
	})

	token, tokenHash, err := GenerateInvitationToken()
	if err != nil {
		t.Fatal(err)
	}
	repository := NewRepository(pool)
	created, err := repository.CreateInvitation(ctx, CreateInvitationParams{
		OrganizationID: organizationID, InvitedByUserID: ownerID,
		Email: inviteeEmail, RoleKey: "member", TokenHash: tokenHash,
		ExpiresAt: time.Now().UTC().Add(DefaultInvitationTTL),
	})
	if err != nil {
		t.Fatalf("create invitation fixture: %v", err)
	}

	if _, err := repository.AcceptInvitation(ctx, inviteeID, "different@example.test", tokenHash); !errors.Is(err, ErrInvitationEmailMismatch) {
		t.Fatalf("wrong email error = %v, want ErrInvitationEmailMismatch", err)
	}

	tokenHashFromRaw, err := HashInvitationToken(token)
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := repository.AcceptInvitation(ctx, inviteeID, inviteeEmail, tokenHashFromRaw)
	if err != nil {
		t.Fatalf("accept invitation: %v", err)
	}
	if accepted.InvitationID != created.ID || accepted.OrganizationID != organizationID || accepted.RoleKey != "member" || accepted.Membership != "active" {
		t.Fatalf("unexpected acceptance result: %+v", accepted)
	}

	var invitationStatus, membershipStatus, roleKey string
	if err := cleanupPool.QueryRow(ctx, `SELECT status FROM tenancy.invitations WHERE id = $1::uuid`, created.ID).Scan(&invitationStatus); err != nil {
		t.Fatal(err)
	}
	if err := cleanupPool.QueryRow(ctx, `SELECT status FROM tenancy.organization_memberships WHERE organization_id = $1::uuid AND user_id = $2::uuid`, organizationID, inviteeID).Scan(&membershipStatus); err != nil {
		t.Fatal(err)
	}
	if err := cleanupPool.QueryRow(ctx, `
SELECT r.role_key FROM iam.role_bindings rb JOIN iam.roles r ON r.id = rb.role_id
WHERE rb.organization_id = $1::uuid AND rb.user_id = $2::uuid AND rb.scope_type = 'organization'
`, organizationID, inviteeID).Scan(&roleKey); err != nil {
		t.Fatal(err)
	}
	if invitationStatus != "accepted" || membershipStatus != "active" || roleKey != "member" {
		t.Fatalf("inconsistent committed acceptance: invitation=%s membership=%s role=%s", invitationStatus, membershipStatus, roleKey)
	}
	if _, err := repository.AcceptInvitation(ctx, inviteeID, inviteeEmail, tokenHash); !errors.Is(err, ErrNotFound) {
		t.Fatalf("reused token error = %v, want ErrNotFound", err)
	}
}
