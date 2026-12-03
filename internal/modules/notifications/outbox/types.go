package outbox

import (
	"context"
	"time"
)

const (
	InvitationCreated = "organization.invitation.created"
	InvitationResent  = "organization.invitation.resent"
)

type Event struct {
	ID               string
	EventType        string
	AggregateType    string
	AggregateID      string
	Payload          []byte
	SecretCiphertext []byte
	SecretKeyID      string
	AttemptCount     int
	MaxAttempts      int
}

type InvitationPayload struct {
	InvitationID     string    `json:"invitation_id"`
	OrganizationID   string    `json:"organization_id"`
	OrganizationName string    `json:"organization_name,omitempty"`
	RecipientEmail   string    `json:"recipient_email"`
	RoleKey          string    `json:"role_key"`
	ExpiresAt        time.Time `json:"expires_at"`
}

type Email struct {
	To        string
	Subject   string
	Body      string
	MessageID string
}

type Store interface {
	Claim(ctx context.Context, workerID string, limit int, leaseDuration time.Duration) ([]Event, error)
	IsCurrentInvitation(ctx context.Context, invitationID, organizationID, email string, tokenHash []byte) (bool, error)
	MarkDelivered(ctx context.Context, eventID, workerID string) error
	MarkSkipped(ctx context.Context, eventID, workerID, reason string) error
	MarkFailed(ctx context.Context, eventID, workerID, reason string, retryAfter time.Duration, permanent bool) error
}

type Mailer interface {
	Send(ctx context.Context, email Email) error
}
