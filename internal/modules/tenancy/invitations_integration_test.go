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

// TestInvitationRepositoryIntegration runs against a migrated disposable
// PostgreSQL database when MYCLOUD_TEST_DATABASE_URL is set.
func TestInvitationRepositoryIntegration(t *testing.T) {

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, cleanupPool := openTenancyIntegrationPools(t, ctx)

	suffixBytes := make([]byte, 8)
	if _, err := rand.Read(suffixBytes); err != nil {
		t.Fatalf("generate test suffix: %v", err)
	}
	suffix := hex.EncodeToString(suffixBytes)
	issuer := "https://mycloud-integration-test.invalid"
	subject := "invitation-test-" + suffix
	email := "inviter-" + suffix + "@example.test"

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin fixture transaction: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID, organizationID, inviteeUserID string
	err = tx.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'Invitation Integration Test')
RETURNING id::text
`, issuer, subject, email).Scan(&userID)
	if err != nil {
		t.Fatalf("create fixture user: %v", err)
	}

	if err := dbscope.SetTenantContext(ctx, tx, userID, ""); err != nil {
		t.Fatalf("set organization creator context: %v", err)
	}
	err = tx.QueryRow(ctx, `
INSERT INTO tenancy.organizations (name, slug, created_by_user_id)
VALUES ($1, $2, $3::uuid)
RETURNING id::text
`, "Invitation Test "+suffix, "invite-test-"+suffix, userID).Scan(&organizationID)
	if err != nil {
		t.Fatalf("create fixture organization: %v", err)
	}

	if err := dbscope.SetTenantContext(ctx, tx, userID, organizationID); err != nil {
		t.Fatalf("set organization tenant context: %v", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (organization_id, user_id, status, joined_at)
VALUES ($1::uuid, $2::uuid, 'active', NOW())
`, organizationID, userID); err != nil {
		t.Fatalf("create fixture membership: %v", err)
	}

	command, err := tx.Exec(ctx, `
INSERT INTO iam.role_bindings (
    organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id
)
SELECT $1::uuid, NULL, $2::uuid, 'organization', r.id, $2::uuid
FROM iam.roles r
WHERE r.scope_type = 'organization' AND r.role_key = 'owner'
`, organizationID, userID)
	if err != nil {
		t.Fatalf("grant fixture owner role: %v", err)
	}
	if command.RowsAffected() != 1 {
		t.Fatal("organization owner role is not seeded")
	}

	// The token lookup now runs as the invited identity. The invitee must
	// exist locally with a verified email matching the invitation address.
	canonicalInviteeEmail := "new.member+" + suffix + "@example.test"
	err = tx.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'Invitation Test Invitee')
RETURNING id::text
`, issuer, "invitation-invitee-"+suffix, canonicalInviteeEmail).Scan(&inviteeUserID)
	if err != nil {
		t.Fatalf("create verified invitee fixture: %v", err)
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit fixtures: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM tenancy.invitations WHERE organization_id = $1::uuid`, organizationID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM iam.role_bindings WHERE organization_id = $1::uuid`, organizationID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM tenancy.organizations WHERE id = $1::uuid`, organizationID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM identity.users WHERE id = $1::uuid`, inviteeUserID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM identity.users WHERE id = $1::uuid`, userID)
	})

	repository := NewRepository(pool)
	inviteeEmail := "New.Member+" + suffix + "@Example.Test"
	token, tokenHash, err := GenerateInvitationToken()
	if err != nil {
		t.Fatalf("generate invitation token: %v", err)
	}
	created, err := repository.CreateInvitation(ctx, CreateInvitationParams{
		OrganizationID:  organizationID,
		InvitedByUserID: userID,
		Email:           inviteeEmail,
		RoleKey:         "member",
		TokenHash:       tokenHash,
		ExpiresAt:       time.Now().UTC().Add(DefaultInvitationTTL),
	})
	if err != nil {
		t.Fatalf("create invitation: %v", err)
	}
	if created.Status != "pending" || created.Email != "new.member+"+suffix+"@example.test" {
		t.Fatalf("unexpected created invitation: %+v", created)
	}

	listed, err := repository.ListInvitations(ctx, userID, organizationID, 50, "")
	if err != nil {
		t.Fatalf("list invitations: %v", err)
	}
	if len(listed.Items) != 1 || listed.Items[0].ID != created.ID {
		t.Fatalf("unexpected invitation list: %+v", listed.Items)
	}

	lookupHash, err := HashInvitationToken(token)
	if err != nil {
		t.Fatalf("hash generated token: %v", err)
	}
	found, err := repository.GetPendingInvitationByTokenHash(ctx, inviteeUserID, lookupHash)
	if err != nil {
		t.Fatalf("lookup pending invitation: %v", err)
	}
	if found.ID != created.ID {
		t.Fatalf("looked up invitation id = %s, want %s", found.ID, created.ID)
	}

	_, duplicateHash, err := GenerateInvitationToken()
	if err != nil {
		t.Fatalf("generate duplicate test token: %v", err)
	}
	_, err = repository.CreateInvitation(ctx, CreateInvitationParams{
		OrganizationID:  organizationID,
		InvitedByUserID: userID,
		Email:           inviteeEmail,
		RoleKey:         "member",
		TokenHash:       duplicateHash,
		ExpiresAt:       time.Now().UTC().Add(DefaultInvitationTTL),
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate pending invitation error = %v, want ErrConflict", err)
	}

	revoked, err := repository.RevokeInvitation(ctx, userID, organizationID, created.ID)
	if err != nil {
		t.Fatalf("revoke invitation: %v", err)
	}
	if revoked.Status != "revoked" {
		t.Fatalf("revoked status = %q, want revoked", revoked.Status)
	}
	if _, err := repository.GetPendingInvitationByTokenHash(ctx, inviteeUserID, lookupHash); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked token lookup error = %v, want ErrNotFound", err)
	}

	revokedAgain, err := repository.RevokeInvitation(ctx, userID, organizationID, created.ID)
	if err != nil {
		t.Fatalf("idempotent revoke: %v", err)
	}
	if revokedAgain.Status != "revoked" {
		t.Fatalf("idempotent revoke status = %q, want revoked", revokedAgain.Status)
	}

	// Insert an old pending invitation to exercise the bounded expiry worker.
	staleHash := make([]byte, InvitationTokenHashBytes)
	if _, err := rand.Read(staleHash); err != nil {
		t.Fatalf("generate stale token hash: %v", err)
	}
	staleEmail := "stale-" + suffix + "@example.test"
	_, err = cleanupPool.Exec(ctx, `
INSERT INTO tenancy.invitations (
    organization_id, email, role_id, scope_type, token_hash, status,
    invited_by_user_id, expires_at, created_at
)
SELECT $1::uuid, $2, r.id, 'organization', $3, 'pending', $4::uuid,
       NOW() - INTERVAL '1 day', NOW() - INTERVAL '2 days'
FROM iam.roles r
WHERE r.scope_type = 'organization' AND r.role_key = 'member'
`, organizationID, staleEmail, staleHash, userID)
	if err != nil {
		t.Fatalf("insert stale invitation fixture: %v", err)
	}

	expiredCount, err := repository.ExpirePendingInvitations(ctx, userID, organizationID, 10)
	if err != nil {
		t.Fatalf("expire pending invitations: %v", err)
	}
	if expiredCount != 1 {
		t.Fatalf("expired count = %d, want 1", expiredCount)
	}

	var finalStatus string
	err = cleanupPool.QueryRow(ctx, `
SELECT status FROM tenancy.invitations
WHERE organization_id = $1::uuid AND email = $2
`, organizationID, staleEmail).Scan(&finalStatus)
	if err != nil {
		t.Fatalf("read stale invitation status: %v", err)
	}
	if finalStatus != "expired" {
		t.Fatalf("stale invitation status = %q, want expired", finalStatus)
	}

}
