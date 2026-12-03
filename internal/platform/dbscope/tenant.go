// Package dbscope provides transaction-local tenant context for PostgreSQL RLS.
// Context is set with set_config(..., true), which is equivalent to SET LOCAL:
// it is automatically cleared when the transaction commits or rolls back.
package dbscope

import (
	"context"
	"encoding/hex"
	"errors"
	"regexp"

	"github.com/jackc/pgx/v5"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89aAbB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)

var ErrInvalidTenantContext = errors.New("invalid tenant database context")

// Beginner is implemented by pgxpool.Pool.
type Beginner interface {
	Begin(context.Context) (pgx.Tx, error)
}

// Validate checks the trusted principal and optional organization identifiers.
func Validate(userID, organizationID string) error {
	if !uuidPattern.MatchString(userID) {
		return ErrInvalidTenantContext
	}
	if organizationID != "" && !uuidPattern.MatchString(organizationID) {
		return ErrInvalidTenantContext
	}
	return nil
}

// SetTenantContext sets transaction-local settings on an already-open transaction.
// Call this before querying any RLS-protected table and on the same pgx.Tx that
// will execute those queries. Never use session-level SET with a connection pool.
func SetTenantContext(ctx context.Context, tx pgx.Tx, userID, organizationID string) error {
	if tx == nil || Validate(userID, organizationID) != nil {
		return ErrInvalidTenantContext
	}
	var appliedUserID, appliedOrganizationID string
	if err := tx.QueryRow(ctx, `
SELECT
    set_config('mycloud.user_id', $1, true),
    set_config('mycloud.organization_id', $2, true)
`, userID, organizationID).Scan(&appliedUserID, &appliedOrganizationID); err != nil {
		return err
	}
	if appliedUserID != userID || appliedOrganizationID != organizationID {
		return ErrInvalidTenantContext
	}
	return nil
}

// SetInvitationTokenContext sets a one-time invitation hash on the same
// transaction as the authenticated user context. The database stores only
// this transaction-local setting; callers must pass the SHA-256 digest, never
// the plaintext invitation token.
func SetInvitationTokenContext(ctx context.Context, tx pgx.Tx, tokenHash []byte) error {
	if tx == nil || len(tokenHash) != 32 {
		return ErrInvalidTenantContext
	}
	encoded := hex.EncodeToString(tokenHash)
	var applied string
	if err := tx.QueryRow(ctx,
		`SELECT set_config('mycloud.invitation_token_hash', $1, true)`,
		encoded,
	).Scan(&applied); err != nil {
		return err
	}
	if applied != encoded {
		return ErrInvalidTenantContext
	}
	return nil
}

// BeginTenantTx opens a transaction and attaches transaction-local identity
// context. The caller must commit or roll back the returned transaction.
func BeginTenantTx(ctx context.Context, db Beginner, userID, organizationID string) (pgx.Tx, error) {
	if db == nil || Validate(userID, organizationID) != nil {
		return nil, ErrInvalidTenantContext
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if err := SetTenantContext(ctx, tx, userID, organizationID); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	return tx, nil
}
