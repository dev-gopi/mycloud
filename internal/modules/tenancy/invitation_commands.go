package tenancy

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
)

// InvitationOutboxSecret is encrypted delivery material. It must contain only
// authenticated ciphertext; plaintext invitation tokens are never persisted.
type InvitationOutboxSecret struct {
	KeyID      string
	Ciphertext []byte
}

func validateInvitationOutboxSecret(secret InvitationOutboxSecret) error {
	if secret.KeyID == "" || len(secret.KeyID) > 64 || len(secret.Ciphertext) < 28 || len(secret.Ciphertext) > 4096 {
		return ErrInvalidInput
	}
	return nil
}

type invitationOutboxPayload struct {
	InvitationID     string    `json:"invitation_id"`
	OrganizationName string    `json:"organization_name,omitempty"`
	OrganizationID   string    `json:"organization_id"`
	RecipientEmail   string    `json:"recipient_email"`
	RoleKey          string    `json:"role_key"`
	ExpiresAt        time.Time `json:"expires_at"`
}

func insertInvitationOutbox(ctx context.Context, tx pgx.Tx, invitation Invitation, eventType string, tokenHash []byte, secret InvitationOutboxSecret) error {
	if err := validateInvitationOutboxSecret(secret); err != nil {
		return err
	}
	var organizationName string
	if err := tx.QueryRow(ctx, `SELECT name FROM tenancy.organizations WHERE id = $1::uuid`, invitation.OrganizationID).Scan(&organizationName); err != nil {
		return fmt.Errorf("load invitation organization name: %w", err)
	}
	payload, err := json.Marshal(invitationOutboxPayload{
		InvitationID:     invitation.ID,
		OrganizationName: organizationName,
		OrganizationID:   invitation.OrganizationID,
		RecipientEmail:   invitation.Email,
		RoleKey:          invitation.RoleKey,
		ExpiresAt:        invitation.ExpiresAt.UTC(),
	})
	if err != nil {
		return fmt.Errorf("marshal invitation outbox payload: %w", err)
	}
	dedupeKey := invitation.ID + ":" + eventType + ":" + hex.EncodeToString(tokenHash)
	_, err = tx.Exec(ctx, `
INSERT INTO platform.outbox_events (
    event_type, aggregate_type, aggregate_id, dedupe_key, payload,
    secret_ciphertext, secret_key_id
)
VALUES ($1, 'organization_invitation', $2::uuid, $3, $4::jsonb, $5, $6)
`, eventType, invitation.ID, dedupeKey, string(payload), secret.Ciphertext, secret.KeyID)
	if err != nil {
		return fmt.Errorf("persist invitation outbox event: %w", err)
	}
	return nil
}

// ResendInvitationWithOutbox rotates the token on an existing pending
// invitation. The invitation update and encrypted delivery event are atomic.
func (r *Repository) ResendInvitationWithOutbox(ctx context.Context, actorUserID, organizationID, invitationID string, tokenHash []byte, expiresAt time.Time, secret InvitationOutboxSecret) (Invitation, error) {
	if r == nil || r.db == nil {
		return Invitation{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) || !IsUUID(invitationID) || len(tokenHash) != InvitationTokenHashBytes {
		return Invitation{}, ErrInvalidInput
	}
	if err := validateInvitationOutboxSecret(secret); err != nil {
		return Invitation{}, err
	}
	if !expiresAt.After(time.Now()) || expiresAt.After(time.Now().Add(MaxInvitationTTL+invitationExpiryClockSkew)) {
		return Invitation{}, ErrInvalidInput
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return Invitation{}, fmt.Errorf("begin resend invitation transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	actorRoles, err := lockInvitationManagerRoles(ctx, tx, actorUserID, organizationID)
	if err != nil {
		return Invitation{}, err
	}

	var current Invitation
	var currentStatus string
	var stillValid bool
	err = tx.QueryRow(ctx, `
SELECT i.id::text, i.organization_id::text, i.email, r.role_key,
       i.status, i.invited_by_user_id::text, i.expires_at, i.created_at,
       (i.expires_at > NOW())
FROM tenancy.invitations i
JOIN iam.roles r ON r.id = i.role_id AND r.scope_type = i.scope_type
WHERE i.id = $1::uuid AND i.organization_id = $2::uuid
FOR UPDATE OF i
`, invitationID, organizationID).Scan(
		&current.ID, &current.OrganizationID, &current.Email, &current.RoleKey,
		&currentStatus, &current.InvitedByUserID, &current.ExpiresAt, &current.CreatedAt,
		&stillValid,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Invitation{}, ErrNotFound
	}
	if err != nil {
		return Invitation{}, fmt.Errorf("lock invitation for resend: %w", err)
	}
	if currentStatus != "pending" {
		return Invitation{}, ErrConflict
	}
	if !stillValid {
		_, updateErr := tx.Exec(ctx, `
UPDATE tenancy.invitations
SET status = 'expired', expired_at = NOW(), updated_at = NOW()
WHERE id = $1::uuid AND status = 'pending' AND expires_at <= NOW()
`, invitationID)
		if updateErr != nil {
			return Invitation{}, fmt.Errorf("expire invitation before resend: %w", updateErr)
		}
		if commitErr := tx.Commit(ctx); commitErr != nil {
			return Invitation{}, fmt.Errorf("commit expired invitation state: %w", commitErr)
		}
		return Invitation{}, ErrConflict
	}
	if !canGrantInvitationRole(actorRoles, current.RoleKey) {
		return Invitation{}, ErrForbidden
	}

	var alreadyMember bool
	err = tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1
    FROM identity.users u
    JOIN tenancy.organization_memberships m ON m.user_id = u.id
    WHERE m.organization_id = $1::uuid
      AND LOWER(u.email) = $2
      AND m.status IN ('active', 'suspended')
)
`, organizationID, current.Email).Scan(&alreadyMember)
	if err != nil {
		return Invitation{}, fmt.Errorf("check membership before resend: %w", err)
	}
	if alreadyMember {
		return Invitation{}, ErrConflict
	}

	current.ExpiresAt = expiresAt.UTC()
	current.Status = "pending"
	_, err = tx.Exec(ctx, `
UPDATE tenancy.invitations
SET token_hash = $2, expires_at = $3, updated_at = NOW()
WHERE id = $1::uuid AND status = 'pending'
`, invitationID, tokenHash, current.ExpiresAt)
	if err != nil {
		return Invitation{}, translateDatabaseError("rotate invitation token", err)
	}
	if err := insertInvitationOutbox(ctx, tx, current, "organization.invitation.resent", tokenHash, secret); err != nil {
		return Invitation{}, fmt.Errorf("insert resend outbox event: %w", err)
	}
	if err := recordAuditEvent(ctx, tx, organizationID, actorUserID, "", "organization.invitation.resent", map[string]any{
		"invitation_id": invitationID, "email": current.Email, "role_key": current.RoleKey, "expires_at": current.ExpiresAt,
	}); err != nil {
		return Invitation{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Invitation{}, fmt.Errorf("commit resend invitation transaction: %w", err)
	}
	return current, nil
}

// GetInvitationForResend returns invitation metadata only after validating
// that the caller currently manages invitations in the organization. The
// subsequent resend operation repeats authorization under row locks.
func (r *Repository) GetInvitationForResend(ctx context.Context, actorUserID, organizationID, invitationID string) (Invitation, error) {
	if r == nil || r.db == nil {
		return Invitation{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) || !IsUUID(invitationID) {
		return Invitation{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return Invitation{}, fmt.Errorf("begin invitation metadata transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := lockInvitationManagerRoles(ctx, tx, actorUserID, organizationID); err != nil {
		return Invitation{}, err
	}
	item, err := scanInvitation(tx.QueryRow(ctx, `
SELECT i.id::text, i.organization_id::text, i.email, r.role_key,
       CASE WHEN i.status = 'pending' AND i.expires_at <= NOW()
            THEN 'expired' ELSE i.status END,
       i.invited_by_user_id::text, i.expires_at, i.created_at
FROM tenancy.invitations i
JOIN iam.roles r ON r.id = i.role_id AND r.scope_type = i.scope_type
WHERE i.id = $1::uuid AND i.organization_id = $2::uuid
`, invitationID, organizationID))
	if err != nil {
		return Invitation{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Invitation{}, fmt.Errorf("commit invitation metadata transaction: %w", err)
	}
	return item, nil
}
