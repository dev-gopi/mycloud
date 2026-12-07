package tenancy

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const (
	invitationCreateLimit = 5
	invitationListLimit   = 60
	invitationRevokeLimit = 10
	invitationResendLimit = 3
	invitationAcceptLimit = 10
	invitationRateWindow  = time.Minute
)

type InvitationRepository interface {
	CreateInvitationWithOutbox(context.Context, CreateInvitationParams, InvitationOutboxSecret) (Invitation, error)
	ListInvitations(context.Context, string, string, int, string) (Page[Invitation], error)
	GetInvitationForResend(context.Context, string, string, string) (Invitation, error)
	RevokeInvitation(context.Context, string, string, string) (Invitation, error)
	ResendInvitationWithOutbox(context.Context, string, string, string, []byte, time.Time, InvitationOutboxSecret) (Invitation, error)
	AcceptInvitation(context.Context, string, string, []byte) (InvitationAcceptance, error)
}

type InvitationRateLimiter interface {
	Allow(context.Context, string, int, time.Duration) (bool, time.Duration, error)
}

type InvitationSecretCipher interface {
	KeyID() string
	Encrypt(plaintext, associatedData []byte) ([]byte, error)
}

type InvitationApplication interface {
	Create(ctx context.Context, actorUserID, organizationID, email, roleKey string) (InvitationDispatch, error)
	List(ctx context.Context, actorUserID, organizationID string, pageSize int, pageToken string) (Page[Invitation], error)
	Revoke(ctx context.Context, actorUserID, organizationID, invitationID string) (Invitation, error)
	Resend(ctx context.Context, actorUserID, organizationID, invitationID string) (InvitationDispatch, error)
	Accept(ctx context.Context, actorUserID, verifiedEmail string, emailVerified bool, rawToken string) (InvitationAcceptance, error)
}

// InvitationDispatch deliberately contains no raw token. The encrypted token
// is committed to the transactional outbox for a future delivery worker.
type InvitationDispatch struct {
	Invitation     Invitation `json:"invitation"`
	DeliveryStatus string     `json:"delivery_status"`
}

type invitationApplication struct {
	repository InvitationRepository
	limiter    InvitationRateLimiter
	cipher     InvitationSecretCipher
	clock      func() time.Time
}

func NewInvitationService(repository InvitationRepository, limiter InvitationRateLimiter, cipher InvitationSecretCipher) InvitationApplication {
	return &invitationApplication{
		repository: repository,
		limiter:    limiter,
		cipher:     cipher,
		clock:      time.Now,
	}
}

func (s *invitationApplication) Create(ctx context.Context, actorUserID, organizationID, email, roleKey string) (InvitationDispatch, error) {
	if err := s.validateDependencies(); err != nil {
		return InvitationDispatch{}, err
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) {
		return InvitationDispatch{}, ErrInvalidInput
	}
	normalizedEmail, err := NormalizeInvitationEmail(email)
	if err != nil {
		return InvitationDispatch{}, err
	}
	roleKey = strings.ToLower(strings.TrimSpace(roleKey))
	if roleKey != "admin" && roleKey != "member" && roleKey != "billing_admin" && roleKey != "security_auditor" {
		return InvitationDispatch{}, ErrInvalidInput
	}
	if err := s.enforceLimit(ctx, actorUserID, "create", invitationCreateLimit); err != nil {
		return InvitationDispatch{}, err
	}

	token, tokenHash, err := GenerateInvitationToken()
	if err != nil {
		return InvitationDispatch{}, fmt.Errorf("generate invitation token: %w", err)
	}
	secret, err := s.encryptToken(token, organizationID, normalizedEmail, roleKey)
	if err != nil {
		return InvitationDispatch{}, err
	}
	invitation, err := s.repository.CreateInvitationWithOutbox(ctx, CreateInvitationParams{
		OrganizationID:  organizationID,
		InvitedByUserID: actorUserID,
		Email:           normalizedEmail,
		RoleKey:         roleKey,
		TokenHash:       tokenHash,
		ExpiresAt:       s.clock().UTC().Add(DefaultInvitationTTL),
	}, secret)
	if err != nil {
		return InvitationDispatch{}, err
	}
	return InvitationDispatch{Invitation: invitation, DeliveryStatus: "queued"}, nil
}

func (s *invitationApplication) List(ctx context.Context, actorUserID, organizationID string, pageSize int, pageToken string) (Page[Invitation], error) {
	if err := s.validateDependencies(); err != nil {
		return Page[Invitation]{}, err
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) {
		return Page[Invitation]{}, ErrInvalidInput
	}
	if err := s.enforceLimit(ctx, actorUserID, "list", invitationListLimit); err != nil {
		return Page[Invitation]{}, err
	}
	return s.repository.ListInvitations(ctx, actorUserID, organizationID, pageSize, pageToken)
}

func (s *invitationApplication) Revoke(ctx context.Context, actorUserID, organizationID, invitationID string) (Invitation, error) {
	if err := s.validateDependencies(); err != nil {
		return Invitation{}, err
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) || !IsUUID(invitationID) {
		return Invitation{}, ErrInvalidInput
	}
	if err := s.enforceLimit(ctx, actorUserID, "revoke", invitationRevokeLimit); err != nil {
		return Invitation{}, err
	}
	return s.repository.RevokeInvitation(ctx, actorUserID, organizationID, invitationID)
}

func (s *invitationApplication) Resend(ctx context.Context, actorUserID, organizationID, invitationID string) (InvitationDispatch, error) {
	if err := s.validateDependencies(); err != nil {
		return InvitationDispatch{}, err
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) || !IsUUID(invitationID) {
		return InvitationDispatch{}, ErrInvalidInput
	}
	if err := s.enforceLimit(ctx, actorUserID, "resend", invitationResendLimit); err != nil {
		return InvitationDispatch{}, err
	}

	// The repository checks the current invitation role and actor permissions
	// again under row locks; the service does not trust stale API-side state.
	target, err := s.repository.GetInvitationForResend(ctx, actorUserID, organizationID, invitationID)
	if err != nil {
		return InvitationDispatch{}, err
	}
	if target.Status != "pending" {
		return InvitationDispatch{}, ErrConflict
	}

	token, tokenHash, err := GenerateInvitationToken()
	if err != nil {
		return InvitationDispatch{}, fmt.Errorf("generate invitation token: %w", err)
	}
	secret, err := s.encryptToken(token, organizationID, target.Email, target.RoleKey)
	if err != nil {
		return InvitationDispatch{}, err
	}
	invitation, err := s.repository.ResendInvitationWithOutbox(
		ctx, actorUserID, organizationID, invitationID, tokenHash,
		s.clock().UTC().Add(DefaultInvitationTTL), secret,
	)
	if err != nil {
		return InvitationDispatch{}, err
	}
	return InvitationDispatch{Invitation: invitation, DeliveryStatus: "queued"}, nil
}

func (s *invitationApplication) Accept(ctx context.Context, actorUserID, verifiedEmail string, emailVerified bool, rawToken string) (InvitationAcceptance, error) {
	if err := s.validateDependencies(); err != nil {
		return InvitationAcceptance{}, err
	}
	if !IsUUID(actorUserID) {
		return InvitationAcceptance{}, ErrInvalidInput
	}
	if !emailVerified {
		return InvitationAcceptance{}, ErrEmailNotVerified
	}
	normalizedEmail, err := NormalizeInvitationEmail(verifiedEmail)
	if err != nil {
		return InvitationAcceptance{}, ErrEmailNotVerified
	}
	tokenHash, err := HashInvitationToken(rawToken)
	if err != nil {
		return InvitationAcceptance{}, ErrNotFound
	}
	if err := s.enforceLimit(ctx, actorUserID, "accept", invitationAcceptLimit); err != nil {
		return InvitationAcceptance{}, err
	}
	return s.repository.AcceptInvitation(ctx, actorUserID, normalizedEmail, tokenHash)
}

func (s *invitationApplication) validateDependencies() error {
	if s == nil || s.repository == nil || s.limiter == nil || s.cipher == nil {
		return fmt.Errorf("invitation service is not configured")
	}
	return nil
}

func (s *invitationApplication) enforceLimit(ctx context.Context, actorUserID, action string, limit int) error {
	key := "mycloud:invitation:" + action + ":" + actorUserID
	allowed, retryAfter, err := s.limiter.Allow(ctx, key, limit, invitationRateWindow)
	if err != nil {
		return fmt.Errorf("check invitation rate limit: %w", err)
	}
	if !allowed {
		return &RateLimitError{RetryAfter: retryAfter}
	}
	return nil
}

func (s *invitationApplication) encryptToken(token, organizationID, email, roleKey string) (InvitationOutboxSecret, error) {
	aad := []byte("mycloud:organization-invitation:v1:" + organizationID + ":" + email + ":" + roleKey)
	ciphertext, err := s.cipher.Encrypt([]byte(token), aad)
	if err != nil {
		return InvitationOutboxSecret{}, fmt.Errorf("encrypt invitation delivery token: %w", err)
	}
	return InvitationOutboxSecret{KeyID: s.cipher.KeyID(), Ciphertext: ciphertext}, nil
}

var _ InvitationRepository = (*Repository)(nil)
var _ InvitationApplication = (*invitationApplication)(nil)
