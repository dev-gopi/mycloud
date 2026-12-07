package tenancy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
)

// InvitationAcceptance is the safe result of accepting an organization
// invitation. It deliberately excludes the invitation token and token hash.
type InvitationAcceptance struct {
	InvitationID   string    `json:"invitation_id"`
	OrganizationID string    `json:"organization_id"`
	Organization   string    `json:"organization_name"`
	Email          string    `json:"email"`
	RoleKey        string    `json:"role_key"`
	Membership     string    `json:"membership_status"`
	AcceptedAt     time.Time `json:"accepted_at"`
}

// AcceptInvitation atomically consumes a pending invitation, activates the
// invited user's organization membership, and grants the invited organization
// role. The caller must supply a SHA-256 token hash and an email obtained from
// the authenticated local identity record.
func (r *Repository) AcceptInvitation(
	ctx context.Context,
	userID string,
	verifiedEmail string,
	tokenHash []byte,
) (InvitationAcceptance, error) {
	if r == nil || r.db == nil {
		return InvitationAcceptance{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(userID) || len(tokenHash) != InvitationTokenHashBytes {
		return InvitationAcceptance{}, ErrInvalidInput
	}
	normalizedEmail, err := NormalizeInvitationEmail(verifiedEmail)
	if err != nil {
		return InvitationAcceptance{}, ErrEmailNotVerified
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, "")
	if err != nil {
		return InvitationAcceptance{}, fmt.Errorf("begin invitation acceptance transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := dbscope.SetInvitationTokenContext(ctx, tx, tokenHash); err != nil {
		return InvitationAcceptance{}, fmt.Errorf("set invitation token context: %w", err)
	}

	var invitationID, organizationID, invitationEmail, roleKey string
	var invitationStatus, organizationName, organizationStatus string
	var inviterID string
	var expiresAt time.Time
	var stillValid bool
	err = tx.QueryRow(ctx, `
SELECT i.id::text,
       i.organization_id::text,
       i.email,
       r.role_key,
       i.status,
       i.invited_by_user_id::text,
       i.expires_at,
       (i.expires_at > NOW()),
       o.name,
       o.status
FROM tenancy.invitations i
JOIN iam.roles r
  ON r.id = i.role_id AND r.scope_type = i.scope_type
JOIN tenancy.organizations o
  ON o.id = i.organization_id
WHERE i.token_hash = $1
FOR UPDATE OF i
`, tokenHash).Scan(
		&invitationID,
		&organizationID,
		&invitationEmail,
		&roleKey,
		&invitationStatus,
		&inviterID,
		&expiresAt,
		&stillValid,
		&organizationName,
		&organizationStatus,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return InvitationAcceptance{}, ErrNotFound
	}
	if err != nil {
		return InvitationAcceptance{}, fmt.Errorf("lock invitation for acceptance: %w", err)
	}
	if err := dbscope.SetTenantContext(ctx, tx, userID, organizationID); err != nil {
		return InvitationAcceptance{}, fmt.Errorf("set accepted organization context: %w", err)
	}

	// Unknown, revoked, accepted and expired invitations all produce the same
	// public not-found response. Persist the expired transition before returning.
	if invitationStatus != "pending" {
		return InvitationAcceptance{}, ErrNotFound
	}
	if !stillValid {
		_, err = tx.Exec(ctx, `
UPDATE tenancy.invitations
SET status = 'expired',
    expired_at = GREATEST(NOW(), expires_at),
    updated_at = NOW()
WHERE id = $1::uuid AND status = 'pending'
`, invitationID)
		if err != nil {
			return InvitationAcceptance{}, fmt.Errorf("expire invitation during acceptance: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return InvitationAcceptance{}, fmt.Errorf("commit expired invitation: %w", err)
		}
		return InvitationAcceptance{}, ErrNotFound
	}
	if organizationStatus != "active" {
		return InvitationAcceptance{}, ErrConflict
	}
	if !strings.EqualFold(invitationEmail, normalizedEmail) {
		return InvitationAcceptance{}, ErrInvitationEmailMismatch
	}

	var membershipStatus string
	err = tx.QueryRow(ctx, `
SELECT status
FROM tenancy.organization_memberships
WHERE organization_id = $1::uuid AND user_id = $2::uuid
FOR UPDATE
`, organizationID, userID).Scan(&membershipStatus)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		_, err = tx.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (
    organization_id, user_id, status, joined_at
)
VALUES ($1::uuid, $2::uuid, 'active', NOW())
`, organizationID, userID)
		if err != nil {
			return InvitationAcceptance{}, translateDatabaseError("create accepted organization membership", err)
		}
	case err != nil:
		return InvitationAcceptance{}, fmt.Errorf("read existing organization membership: %w", err)
	case membershipStatus == "removed":
		_, err = tx.Exec(ctx, `
UPDATE tenancy.organization_memberships
SET status = 'active', joined_at = NOW(), updated_at = NOW()
WHERE organization_id = $1::uuid AND user_id = $2::uuid AND status = 'removed'
`, organizationID, userID)
		if err != nil {
			return InvitationAcceptance{}, fmt.Errorf("reactivate removed organization membership: %w", err)
		}
		// A removed member must not regain previous project access implicitly.
		_, err = tx.Exec(ctx, `
UPDATE tenancy.project_memberships
SET status = 'removed', updated_at = NOW()
WHERE organization_id = $1::uuid AND user_id = $2::uuid
  AND status IN ('active', 'pending', 'suspended')
`, organizationID, userID)
		if err != nil {
			return InvitationAcceptance{}, fmt.Errorf("clear previous project memberships: %w", err)
		}
		_, err = tx.Exec(ctx, `
DELETE FROM iam.role_bindings
WHERE organization_id = $1::uuid AND user_id = $2::uuid
`, organizationID, userID)
		if err != nil {
			return InvitationAcceptance{}, fmt.Errorf("clear previous role bindings: %w", err)
		}
	default:
		// Existing active, pending or suspended membership is not silently
		// changed by accepting another invitation.
		return InvitationAcceptance{}, ErrConflict
	}

	command, err := tx.Exec(ctx, `
INSERT INTO iam.role_bindings (
    organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id
)
SELECT $1::uuid, NULL, $2::uuid, 'organization', r.id, $3::uuid
FROM iam.roles r
WHERE r.scope_type = 'organization' AND r.role_key = $4
`, organizationID, userID, inviterID, roleKey)
	if err != nil {
		return InvitationAcceptance{}, fmt.Errorf("grant accepted organization role: %w", err)
	}
	if command.RowsAffected() != 1 {
		return InvitationAcceptance{}, errors.New("invitation organization role no longer exists")
	}

	if err := recordAuditEvent(ctx, tx, organizationID, userID, userID, "organization.invitation.accepted", map[string]any{
		"invitation_id": invitationID, "email": invitationEmail, "role_key": roleKey, "invited_by_user_id": inviterID,
	}); err != nil {
		return InvitationAcceptance{}, err
	}

	var acceptedAt time.Time
	err = tx.QueryRow(ctx, `
UPDATE tenancy.invitations
SET status = 'accepted',
    accepted_by_user_id = $2::uuid,
    accepted_at = NOW(),
    updated_at = NOW()
WHERE id = $1::uuid
  AND status = 'pending'
  AND expires_at > NOW()
  AND token_hash = $3
RETURNING accepted_at
`, invitationID, userID, tokenHash).Scan(&acceptedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return InvitationAcceptance{}, ErrNotFound
	}
	if err != nil {
		return InvitationAcceptance{}, fmt.Errorf("mark invitation accepted: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return InvitationAcceptance{}, fmt.Errorf("commit invitation acceptance: %w", err)
	}

	return InvitationAcceptance{
		InvitationID:   invitationID,
		OrganizationID: organizationID,
		Organization:   organizationName,
		Email:          invitationEmail,
		RoleKey:        roleKey,
		Membership:     "active",
		AcceptedAt:     acceptedAt,
	}, nil
}
