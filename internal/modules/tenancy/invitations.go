package tenancy

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/mail"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
)

const (
	InvitationTokenBytes      = 32
	InvitationTokenHashBytes  = sha256.Size
	DefaultInvitationTTL      = 7 * 24 * time.Hour
	MaxInvitationTTL          = 7 * 24 * time.Hour
	maxInvitationExpiryBatch  = 1000
	invitationExpiryClockSkew = time.Minute
)

// Invitation contains safe invitation metadata. It deliberately excludes the
// token hash and plaintext token.
type Invitation struct {
	ID              string    `json:"id"`
	OrganizationID  string    `json:"organization_id"`
	Email           string    `json:"email"`
	RoleKey         string    `json:"role_key"`
	Status          string    `json:"status"`
	InvitedByUserID string    `json:"invited_by_user_id"`
	ExpiresAt       time.Time `json:"expires_at"`
	CreatedAt       time.Time `json:"created_at"`
}

func (i Invitation) GetID() string { return i.ID }

// CreateInvitationParams is the repository input. TokenHash must be the
// SHA-256 digest returned by HashInvitationToken/GenerateInvitationToken.
// The plaintext token must never be passed to or persisted by the repository.
type CreateInvitationParams struct {
	OrganizationID  string
	InvitedByUserID string
	Email           string
	RoleKey         string
	TokenHash       []byte
	ExpiresAt       time.Time
}

// GenerateInvitationToken creates a 256-bit, URL-safe, one-time token and its
// SHA-256 digest. Persist only the digest; return the plaintext token to the
// caller once so a later delivery layer can send it to the invitee.
func GenerateInvitationToken() (token string, tokenHash []byte, err error) {
	raw := make([]byte, InvitationTokenBytes)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return "", nil, fmt.Errorf("generate invitation token: %w", err)
	}

	token = base64.RawURLEncoding.EncodeToString(raw)
	digest := sha256.Sum256(raw)
	return token, append([]byte(nil), digest[:]...), nil
}

// HashInvitationToken validates the canonical token encoding and returns the
// digest used for indexed database lookup. Invalid tokens are indistinguishable
// from unknown tokens at API boundaries.
func HashInvitationToken(token string) ([]byte, error) {
	if token == "" || len(token) > 128 {
		return nil, ErrInvalidInput
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != InvitationTokenBytes || base64.RawURLEncoding.EncodeToString(raw) != token {
		return nil, ErrInvalidInput
	}
	digest := sha256.Sum256(raw)
	return append([]byte(nil), digest[:]...), nil
}

// NormalizeInvitationEmail normalizes the address used for invitation
// matching. MyCloud treats invitation email addresses case-insensitively.
func NormalizeInvitationEmail(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 254 || strings.ContainsAny(value, "\r\n\x00") {
		return "", ErrInvalidInput
	}

	parsed, err := mail.ParseAddress(value)
	if err != nil || parsed.Address != value {
		return "", ErrInvalidInput
	}

	normalized := strings.ToLower(parsed.Address)
	if len(normalized) > 254 || strings.ContainsAny(normalized, " \t\r\n") {
		return "", ErrInvalidInput
	}
	return normalized, nil
}

// CreateInvitation authorizes the inviter, expires any stale invitation for
// the same organization/email, then inserts a new invitation transactionally.
// Owners can grant organization IAM roles, including security_auditor. Admins
// can grant non-administrative member and billing roles only. The account root
// (organization creator/owner) cannot be invited or delegated.
func (r *Repository) CreateInvitation(ctx context.Context, params CreateInvitationParams) (Invitation, error) {
	return r.createInvitation(ctx, params, nil)
}

// CreateInvitationWithOutbox atomically creates an invitation and its encrypted
// delivery event. The plaintext token is never sent to this repository.
func (r *Repository) CreateInvitationWithOutbox(ctx context.Context, params CreateInvitationParams, secret InvitationOutboxSecret) (Invitation, error) {
	if err := validateInvitationOutboxSecret(secret); err != nil {
		return Invitation{}, err
	}
	return r.createInvitation(ctx, params, &secret)
}

func (r *Repository) createInvitation(ctx context.Context, params CreateInvitationParams, secret *InvitationOutboxSecret) (Invitation, error) {
	if r == nil || r.db == nil {
		return Invitation{}, errors.New("tenancy repository is not configured")
	}
	params, err := validateCreateInvitationParams(params, time.Now())
	if err != nil {
		return Invitation{}, err
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, params.InvitedByUserID, params.OrganizationID)
	if err != nil {
		return Invitation{}, fmt.Errorf("begin invitation transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	actorRoles, err := lockInvitationManagerRoles(ctx, tx, params.InvitedByUserID, params.OrganizationID)
	if err != nil {
		return Invitation{}, err
	}
	if !canGrantInvitationRole(actorRoles, params.RoleKey) {
		return Invitation{}, ErrForbidden
	}

	// Expire stale invitations before inserting, so the partial unique index
	// can enforce one active pending invitation per organization/email.
	_, err = tx.Exec(ctx, `
UPDATE tenancy.invitations
SET status = 'expired', expired_at = NOW(), updated_at = NOW()
WHERE organization_id = $1::uuid
  AND email = $2
  AND status = 'pending'
  AND expires_at <= NOW()
`, params.OrganizationID, params.Email)
	if err != nil {
		return Invitation{}, fmt.Errorf("expire previous invitation: %w", err)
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
`, params.OrganizationID, params.Email).Scan(&alreadyMember)
	if err != nil {
		return Invitation{}, fmt.Errorf("check existing organization membership: %w", err)
	}
	if alreadyMember {
		return Invitation{}, ErrConflict
	}

	var invitation Invitation
	err = tx.QueryRow(ctx, `
INSERT INTO tenancy.invitations (
    organization_id,
    email,
    role_id,
    scope_type,
    token_hash,
    status,
    invited_by_user_id,
    expires_at
)
SELECT
    $1::uuid,
    $2,
    r.id,
    'organization',
    $3,
    'pending',
    $4::uuid,
    $5
FROM iam.roles r
WHERE r.scope_type = 'organization'
  AND r.role_key = $6
RETURNING id::text, organization_id::text, email, status,
          invited_by_user_id::text, expires_at, created_at
`, params.OrganizationID, params.Email, params.TokenHash, params.InvitedByUserID, params.ExpiresAt.UTC(), params.RoleKey).Scan(
		&invitation.ID,
		&invitation.OrganizationID,
		&invitation.Email,
		&invitation.Status,
		&invitation.InvitedByUserID,
		&invitation.ExpiresAt,
		&invitation.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Invitation{}, ErrInvalidInput
	}
	if err != nil {
		return Invitation{}, translateDatabaseError("create invitation", err)
	}
	invitation.RoleKey = params.RoleKey
	if err := recordAuditEvent(ctx, tx, params.OrganizationID, params.InvitedByUserID, "", "organization.invitation.created", map[string]any{
		"invitation_id": invitation.ID, "email": invitation.Email, "role_key": invitation.RoleKey, "expires_at": invitation.ExpiresAt.UTC(),
	}); err != nil {
		return Invitation{}, err
	}

	if secret != nil {
		if err := insertInvitationOutbox(ctx, tx, invitation, "organization.invitation.created", params.TokenHash, *secret); err != nil {
			return Invitation{}, fmt.Errorf("insert invitation outbox event: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return Invitation{}, fmt.Errorf("commit invitation transaction: %w", err)
	}
	return invitation, nil
}

// ListInvitations returns organization invitations to an active owner/admin.
// It exposes only safe metadata, never token hashes.
func (r *Repository) ListInvitations(ctx context.Context, actorUserID, organizationID string, pageSize int, pageToken string) (Page[Invitation], error) {
	if r == nil || r.db == nil {
		return Page[Invitation]{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) {
		return Page[Invitation]{}, ErrInvalidInput
	}
	pageSize, cursor, err := normalizePage(pageSize, pageToken)
	if err != nil {
		return Page[Invitation]{}, err
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return Page[Invitation]{}, fmt.Errorf("begin list invitations transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := lockInvitationManagerRoles(ctx, tx, actorUserID, organizationID); err != nil {
		return Page[Invitation]{}, err
	}

	rows, err := tx.Query(ctx, `
SELECT i.id::text, i.organization_id::text, i.email, r.role_key,
       CASE WHEN i.status = 'pending' AND i.expires_at <= NOW()
            THEN 'expired' ELSE i.status END,
       i.invited_by_user_id::text, i.expires_at, i.created_at
FROM tenancy.invitations i
JOIN iam.roles r ON r.id = i.role_id AND r.scope_type = i.scope_type
WHERE i.organization_id = $1::uuid
  AND ($2::uuid IS NULL OR i.id > $2::uuid)
ORDER BY i.id
LIMIT $3
`, organizationID, nullableString(cursor), pageSize+1)
	if err != nil {
		return Page[Invitation]{}, fmt.Errorf("list invitations: %w", err)
	}

	items := make([]Invitation, 0, pageSize+1)
	for rows.Next() {
		var item Invitation
		if err := rows.Scan(
			&item.ID, &item.OrganizationID, &item.Email, &item.RoleKey,
			&item.Status, &item.InvitedByUserID, &item.ExpiresAt, &item.CreatedAt,
		); err != nil {
			rows.Close()
			return Page[Invitation]{}, fmt.Errorf("scan invitation: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return Page[Invitation]{}, fmt.Errorf("iterate invitations: %w", err)
	}
	rows.Close()

	if err := tx.Commit(ctx); err != nil {
		return Page[Invitation]{}, fmt.Errorf("commit list invitations transaction: %w", err)
	}
	return makePage(items, pageSize), nil
}

// GetPendingInvitationByTokenHash is used by the later acceptance workflow.
// Expired, revoked, accepted and unknown tokens all return ErrNotFound so the
// API does not disclose whether a particular token ever existed.
func (r *Repository) GetPendingInvitationByTokenHash(ctx context.Context, userID string, tokenHash []byte) (Invitation, error) {
	if r == nil || r.db == nil {
		return Invitation{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(userID) || len(tokenHash) != InvitationTokenHashBytes {
		return Invitation{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, "")
	if err != nil {
		return Invitation{}, fmt.Errorf("begin invitation token lookup: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := dbscope.SetInvitationTokenContext(ctx, tx, tokenHash); err != nil {
		return Invitation{}, fmt.Errorf("set invitation token context: %w", err)
	}

	// Expire a stale token while its transaction-local hash authorizes access
	// to this single invitation row. The trigger constrains recipient updates
	// to this status-only expiry transition.
	_, err = tx.Exec(ctx, `
UPDATE tenancy.invitations
SET status = 'expired', expired_at = GREATEST(NOW(), expires_at), updated_at = NOW()
WHERE token_hash = $1
  AND status = 'pending'
  AND expires_at <= NOW()
`, tokenHash)
	if err != nil {
		return Invitation{}, fmt.Errorf("expire invitation during token lookup: %w", err)
	}

	var item Invitation
	err = tx.QueryRow(ctx, `
SELECT i.id::text, i.organization_id::text, i.email, r.role_key,
       i.status, i.invited_by_user_id::text, i.expires_at, i.created_at
FROM tenancy.invitations i
JOIN iam.roles r ON r.id = i.role_id AND r.scope_type = i.scope_type
WHERE i.token_hash = $1
  AND i.status = 'pending'
  AND i.expires_at > NOW()
`, tokenHash).Scan(
		&item.ID, &item.OrganizationID, &item.Email, &item.RoleKey,
		&item.Status, &item.InvitedByUserID, &item.ExpiresAt, &item.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		if commitErr := tx.Commit(ctx); commitErr != nil {
			return Invitation{}, fmt.Errorf("commit invitation token lookup: %w", commitErr)
		}
		return Invitation{}, ErrNotFound
	}
	if err != nil {
		return Invitation{}, fmt.Errorf("get pending invitation: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Invitation{}, fmt.Errorf("commit invitation token lookup: %w", err)
	}
	return item, nil
}

// RevokeInvitation is idempotent for an already revoked invitation. An
// accepted invitation cannot be revoked; membership removal is a separate
// operation and must not be confused with invitation revocation.
func (r *Repository) RevokeInvitation(ctx context.Context, actorUserID, organizationID, invitationID string) (Invitation, error) {
	if r == nil || r.db == nil {
		return Invitation{}, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) || !IsUUID(invitationID) {
		return Invitation{}, ErrInvalidInput
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return Invitation{}, fmt.Errorf("begin revoke invitation transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := lockInvitationManagerRoles(ctx, tx, actorUserID, organizationID); err != nil {
		return Invitation{}, err
	}

	var currentStatus, invitationEmail, invitationRole string
	err = tx.QueryRow(ctx, `
SELECT i.status, i.email, r.role_key
FROM tenancy.invitations i
JOIN iam.roles r ON r.id = i.role_id AND r.scope_type = i.scope_type
WHERE i.id = $1::uuid AND i.organization_id = $2::uuid
FOR UPDATE OF i
`, invitationID, organizationID).Scan(&currentStatus, &invitationEmail, &invitationRole)
	if errors.Is(err, pgx.ErrNoRows) {
		return Invitation{}, ErrNotFound
	}
	if err != nil {
		return Invitation{}, fmt.Errorf("lock invitation for revocation: %w", err)
	}

	switch currentStatus {
	case "accepted":
		return Invitation{}, ErrConflict
	case "revoked", "expired":
		// Already terminal; return it idempotently below.
	case "pending":
		// Decide revoked-vs-expired using database time in the UPDATE itself,
		// avoiding a race where the invitation expires after the locking SELECT.
		_, err = tx.Exec(ctx, `
UPDATE tenancy.invitations
SET status = CASE WHEN expires_at <= NOW() THEN 'expired' ELSE 'revoked' END,
    expired_at = CASE WHEN expires_at <= NOW() THEN NOW() ELSE NULL END,
    revoked_by_user_id = CASE WHEN expires_at > NOW() THEN $2::uuid ELSE NULL END,
    revoked_at = CASE WHEN expires_at > NOW() THEN NOW() ELSE NULL END,
    updated_at = NOW()
WHERE id = $1::uuid AND status = 'pending'
`, invitationID, actorUserID)
		if err != nil {
			return Invitation{}, fmt.Errorf("update invitation status: %w", err)
		}
	default:
		return Invitation{}, ErrConflict
	}

	item, err := scanInvitation(tx.QueryRow(ctx, `
SELECT i.id::text, i.organization_id::text, i.email, r.role_key,
       i.status, i.invited_by_user_id::text, i.expires_at, i.created_at
FROM tenancy.invitations i
JOIN iam.roles r ON r.id = i.role_id AND r.scope_type = i.scope_type
WHERE i.id = $1::uuid
`, invitationID))
	if err != nil {
		return Invitation{}, fmt.Errorf("read revoked invitation: %w", err)
	}
	if currentStatus == "pending" && item.Status == "revoked" {
		if err := recordAuditEvent(ctx, tx, organizationID, actorUserID, "", "organization.invitation.revoked", map[string]any{
			"invitation_id": invitationID, "email": invitationEmail, "role_key": invitationRole,
		}); err != nil {
			return Invitation{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Invitation{}, fmt.Errorf("commit revoke invitation transaction: %w", err)
	}
	return item, nil
}

// ExpirePendingInvitations expires at most batchSize rows. SKIP LOCKED allows
// multiple workers to run this sweeper without processing the same row twice.
func (r *Repository) ExpirePendingInvitations(ctx context.Context, actorUserID, organizationID string, batchSize int) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("tenancy repository is not configured")
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) || batchSize < 1 || batchSize > maxInvitationExpiryBatch {
		return 0, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return 0, fmt.Errorf("begin invitation expiry transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := lockInvitationManagerRoles(ctx, tx, actorUserID, organizationID); err != nil {
		return 0, err
	}
	result, err := tx.Exec(ctx, `
WITH expired_batch AS (
    SELECT id
    FROM tenancy.invitations
    WHERE organization_id = $1::uuid
      AND status = 'pending'
      AND expires_at <= NOW()
    ORDER BY expires_at, id
    LIMIT $2
    FOR UPDATE SKIP LOCKED
)
UPDATE tenancy.invitations i
SET status = 'expired', expired_at = GREATEST(NOW(), i.expires_at), updated_at = NOW()
FROM expired_batch b
WHERE i.id = b.id
`, organizationID, batchSize)
	if err != nil {
		return 0, fmt.Errorf("expire pending invitations: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit invitation expiry: %w", err)
	}
	return result.RowsAffected(), nil
}

func lockInvitationManagerRoles(ctx context.Context, tx pgx.Tx, actorUserID, organizationID string) (map[string]struct{}, error) {
	if !IsUUID(actorUserID) || !IsUUID(organizationID) {
		return nil, ErrInvalidInput
	}
	rows, err := tx.Query(ctx, `
SELECT r.role_key
FROM tenancy.organization_memberships om
JOIN tenancy.organizations o ON o.id = om.organization_id
JOIN iam.role_bindings rb
  ON rb.organization_id = om.organization_id
 AND rb.user_id = om.user_id
 AND rb.scope_type = 'organization'
 AND rb.project_id IS NULL
JOIN iam.roles r ON r.id = rb.role_id AND r.scope_type = rb.scope_type
JOIN iam.role_permissions rp
  ON rp.scope_type = rb.scope_type AND rp.role_id = rb.role_id
WHERE om.organization_id = $1::uuid
  AND om.user_id = $2::uuid
  AND om.status = 'active'
  AND o.status = 'active'
  AND rp.permission_key = 'organizations.members.manage'
FOR SHARE OF om, o, rb
`, organizationID, actorUserID)
	if err != nil {
		return nil, fmt.Errorf("authorize invitation management: %w", err)
	}
	defer rows.Close()

	roles := make(map[string]struct{})
	for rows.Next() {
		var roleKey string
		if err := rows.Scan(&roleKey); err != nil {
			return nil, fmt.Errorf("scan invitation manager role: %w", err)
		}
		roles[roleKey] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate invitation manager roles: %w", err)
	}
	if len(roles) == 0 {
		return nil, ErrForbidden
	}
	return roles, nil
}

func canGrantInvitationRole(actorRoles map[string]struct{}, targetRole string) bool {
	if _, ok := actorRoles["owner"]; ok {
		return targetRole == "admin" || targetRole == "member" || targetRole == "billing_admin" || targetRole == "security_auditor"
	}
	if _, ok := actorRoles["admin"]; ok {
		return targetRole == "member" || targetRole == "billing_admin"
	}
	return false
}

func validateCreateInvitationParams(params CreateInvitationParams, now time.Time) (CreateInvitationParams, error) {
	if !IsUUID(params.OrganizationID) || !IsUUID(params.InvitedByUserID) {
		return CreateInvitationParams{}, ErrInvalidInput
	}
	email, err := NormalizeInvitationEmail(params.Email)
	if err != nil {
		return CreateInvitationParams{}, err
	}
	params.Email = email
	params.RoleKey = strings.TrimSpace(strings.ToLower(params.RoleKey))
	if params.RoleKey != "admin" && params.RoleKey != "member" && params.RoleKey != "billing_admin" && params.RoleKey != "security_auditor" {
		return CreateInvitationParams{}, ErrInvalidInput
	}
	if len(params.TokenHash) != InvitationTokenHashBytes {
		return CreateInvitationParams{}, ErrInvalidInput
	}
	if !params.ExpiresAt.After(now) || params.ExpiresAt.After(now.Add(MaxInvitationTTL+invitationExpiryClockSkew)) {
		return CreateInvitationParams{}, ErrInvalidInput
	}
	params.ExpiresAt = params.ExpiresAt.UTC()
	params.TokenHash = append([]byte(nil), params.TokenHash...)
	return params, nil
}

func scanInvitation(row pgx.Row) (Invitation, error) {
	var item Invitation
	err := row.Scan(
		&item.ID, &item.OrganizationID, &item.Email, &item.RoleKey,
		&item.Status, &item.InvitedByUserID, &item.ExpiresAt, &item.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Invitation{}, ErrNotFound
	}
	return item, err
}
