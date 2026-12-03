package identity

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

var ErrUserNotActive = errors.New("local user is not active")

type QueryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type Profile struct {
	Issuer            string
	Subject           string
	Email             string
	EmailVerified     bool
	DisplayName       string
	PreferredUsername string
}

type User struct {
	ID            string `json:"id"`
	Email         string `json:"email,omitempty"`
	EmailVerified bool   `json:"email_verified"`
	DisplayName   string `json:"display_name,omitempty"`
	Status        string `json:"status"`
}

type UserSynchronizer interface {
	SyncAuthenticatedUser(ctx context.Context, profile Profile) (User, error)
}

type Repository struct {
	db QueryRower
}

func NewRepository(db QueryRower) *Repository {
	return &Repository{db: db}
}

func (r *Repository) SyncAuthenticatedUser(ctx context.Context, profile Profile) (User, error) {
	if r == nil || r.db == nil {
		return User{}, errors.New("identity repository is not configured")
	}
	if strings.TrimSpace(profile.Issuer) == "" || strings.TrimSpace(profile.Subject) == "" {
		return User{}, errors.New("issuer and subject are required for identity synchronization")
	}

	displayName := strings.TrimSpace(profile.DisplayName)
	if displayName == "" {
		displayName = strings.TrimSpace(profile.PreferredUsername)
	}

	const query = `
INSERT INTO identity.users (
    issuer,
    subject,
    email,
    email_verified,
    display_name,
    last_authenticated_at
)
VALUES ($1, $2, NULLIF($3, ''), $4, NULLIF($5, ''), NOW())
ON CONFLICT (issuer, subject) DO UPDATE
SET
    email = COALESCE(EXCLUDED.email, identity.users.email),
    email_verified = CASE
        WHEN EXCLUDED.email IS NULL THEN identity.users.email_verified
        ELSE EXCLUDED.email_verified
    END,
    display_name = COALESCE(EXCLUDED.display_name, identity.users.display_name),
    last_authenticated_at = NOW(),
    updated_at = NOW()
WHERE identity.users.status = 'active'
RETURNING id::text, COALESCE(email, ''), email_verified, COALESCE(display_name, ''), status
`

	var user User
	err := r.db.QueryRow(
		ctx,
		query,
		profile.Issuer,
		profile.Subject,
		strings.TrimSpace(profile.Email),
		profile.EmailVerified,
		displayName,
	).Scan(&user.ID, &user.Email, &user.EmailVerified, &user.DisplayName, &user.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrUserNotActive
	}
	if err != nil {
		return User{}, fmt.Errorf("synchronize authenticated identity: %w", err)
	}
	return user, nil
}
