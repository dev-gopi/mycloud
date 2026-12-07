package tenancy

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const (
	membershipListLimit   = 60
	membershipChangeLimit = 10
	membershipRateWindow  = time.Minute
)

type MembershipRepository interface {
	ListOrganizationMembers(context.Context, string, string, int, string) (Page[OrganizationMember], error)
	ChangeOrganizationMemberRole(context.Context, string, string, string, string) (OrganizationMember, error)
	SetOrganizationMemberStatus(context.Context, string, string, string, string) (OrganizationMember, error)
}

type MembershipApplication interface {
	List(ctx context.Context, actorUserID, organizationID string, pageSize int, pageToken string) (Page[OrganizationMember], error)
	ChangeRole(ctx context.Context, actorUserID, organizationID, memberUserID, roleKey string) (OrganizationMember, error)
	Suspend(ctx context.Context, actorUserID, organizationID, memberUserID string) (OrganizationMember, error)
	Reactivate(ctx context.Context, actorUserID, organizationID, memberUserID string) (OrganizationMember, error)
	Remove(ctx context.Context, actorUserID, organizationID, memberUserID string) (OrganizationMember, error)
}

type membershipApplication struct {
	repository MembershipRepository
	limiter    InvitationRateLimiter
}

func NewMembershipService(repository MembershipRepository, limiter InvitationRateLimiter) MembershipApplication {
	return &membershipApplication{repository: repository, limiter: limiter}
}

func (s *membershipApplication) List(ctx context.Context, actorUserID, organizationID string, pageSize int, pageToken string) (Page[OrganizationMember], error) {
	if err := s.validate(); err != nil {
		return Page[OrganizationMember]{}, err
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) {
		return Page[OrganizationMember]{}, ErrInvalidInput
	}
	if err := s.enforceLimit(ctx, actorUserID, "list", membershipListLimit); err != nil {
		return Page[OrganizationMember]{}, err
	}
	return s.repository.ListOrganizationMembers(ctx, actorUserID, organizationID, pageSize, pageToken)
}

func (s *membershipApplication) ChangeRole(ctx context.Context, actorUserID, organizationID, memberUserID, roleKey string) (OrganizationMember, error) {
	if err := s.validate(); err != nil {
		return OrganizationMember{}, err
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) || !IsUUID(memberUserID) {
		return OrganizationMember{}, ErrInvalidInput
	}
	roleKey = strings.ToLower(strings.TrimSpace(roleKey))
	if roleKey != "admin" && roleKey != "member" && roleKey != "billing_admin" && roleKey != "security_auditor" {
		return OrganizationMember{}, ErrInvalidInput
	}
	if err := s.enforceLimit(ctx, actorUserID, "change-role", membershipChangeLimit); err != nil {
		return OrganizationMember{}, err
	}
	return s.repository.ChangeOrganizationMemberRole(ctx, actorUserID, organizationID, memberUserID, roleKey)
}

func (s *membershipApplication) Suspend(ctx context.Context, actorUserID, organizationID, memberUserID string) (OrganizationMember, error) {
	return s.setStatus(ctx, actorUserID, organizationID, memberUserID, "suspended", "suspend")
}

func (s *membershipApplication) Reactivate(ctx context.Context, actorUserID, organizationID, memberUserID string) (OrganizationMember, error) {
	return s.setStatus(ctx, actorUserID, organizationID, memberUserID, "active", "reactivate")
}

func (s *membershipApplication) Remove(ctx context.Context, actorUserID, organizationID, memberUserID string) (OrganizationMember, error) {
	return s.setStatus(ctx, actorUserID, organizationID, memberUserID, "removed", "remove")
}

func (s *membershipApplication) setStatus(ctx context.Context, actorUserID, organizationID, memberUserID, status, action string) (OrganizationMember, error) {
	if err := s.validate(); err != nil {
		return OrganizationMember{}, err
	}
	if !IsUUID(actorUserID) || !IsUUID(organizationID) || !IsUUID(memberUserID) {
		return OrganizationMember{}, ErrInvalidInput
	}
	if err := s.enforceLimit(ctx, actorUserID, action, membershipChangeLimit); err != nil {
		return OrganizationMember{}, err
	}
	return s.repository.SetOrganizationMemberStatus(ctx, actorUserID, organizationID, memberUserID, status)
}

func (s *membershipApplication) validate() error {
	if s == nil || s.repository == nil || s.limiter == nil {
		return fmt.Errorf("membership service is not configured")
	}
	return nil
}

func (s *membershipApplication) enforceLimit(ctx context.Context, actorUserID, action string, limit int) error {
	key := "mycloud:membership:" + action + ":" + actorUserID
	allowed, retryAfter, err := s.limiter.Allow(ctx, key, limit, membershipRateWindow)
	if err != nil {
		return fmt.Errorf("check membership rate limit: %w", err)
	}
	if !allowed {
		return &RateLimitError{RetryAfter: retryAfter}
	}
	return nil
}

var _ MembershipRepository = (*Repository)(nil)
var _ MembershipApplication = (*membershipApplication)(nil)
