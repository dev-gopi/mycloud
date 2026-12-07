package compute

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
)

type Service struct{ repository Repository }

func NewService(repository Repository) *Service { return &Service{repository: repository} }

func (s *Service) Register(ctx context.Context, userID, organizationID string, input RegisterHostInput) (Registration, error) {
	if s == nil || s.repository == nil {
		return Registration{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID) != nil || ValidateRegisterHostInput(input) != nil {
		return Registration{}, ErrInvalidInput
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return Registration{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	hash := sha256.Sum256([]byte(token))
	host, err := s.repository.Register(ctx, userID, organizationID, input, hash[:])
	if err != nil {
		return Registration{}, err
	}
	return Registration{Host: host, EnrollmentToken: token}, nil
}

func (s *Service) List(ctx context.Context, userID, organizationID string) ([]Host, error) {
	if s == nil || s.repository == nil {
		return nil, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID) != nil {
		return nil, ErrInvalidInput
	}
	return s.repository.List(ctx, userID, organizationID)
}

func (s *Service) Get(ctx context.Context, userID, organizationID, hostID string) (Host, error) {
	if s == nil || s.repository == nil {
		return Host{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID) != nil || !uuidPattern.MatchString(hostID) {
		return Host{}, ErrInvalidInput
	}
	return s.repository.Get(ctx, userID, organizationID, hostID)
}

func (s *Service) SetStatus(ctx context.Context, userID, organizationID, hostID string, input SetHostStatusInput) (Host, error) {
	if s == nil || s.repository == nil {
		return Host{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID) != nil || !uuidPattern.MatchString(hostID) || ValidateSetHostStatus(input) != nil {
		return Host{}, ErrInvalidInput
	}
	return s.repository.SetStatus(ctx, userID, organizationID, hostID, input.Status)
}

func (s *Service) Heartbeat(ctx context.Context, hostID, token string, capacity Capacity) error {
	if s == nil || s.repository == nil {
		return ErrNotConfigured
	}
	if !uuidPattern.MatchString(hostID) || len(token) < 40 || len(token) > 64 || strings.TrimSpace(token) != token || ValidateCapacity(capacity) != nil {
		return ErrInvalidInput
	}
	hash := sha256.Sum256([]byte(token))
	return s.repository.Heartbeat(ctx, hostID, hash[:], capacity)
}

var _ Application = (*Service)(nil)
