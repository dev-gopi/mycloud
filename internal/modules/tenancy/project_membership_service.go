package tenancy

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const (
	projectMembershipListLimit   = 60
	projectMembershipChangeLimit = 10
	projectMembershipRateWindow  = time.Minute
)

// ProjectMembershipRepository owns transactional project membership and
// project-scoped role-binding mutations.
type ProjectMembershipRepository interface {
	ListProjectMembers(context.Context, string, string, string, int, string) (Page[ProjectMember], error)
	AddProjectMember(context.Context, string, string, string, string, string) (ProjectMember, error)
	ChangeProjectMemberRole(context.Context, string, string, string, string, string) (ProjectMember, error)
	SetProjectMemberStatus(context.Context, string, string, string, string, string) (ProjectMember, error)
}

// ProjectMembershipApplication is the API-facing project IAM contract. A
// project member must already be an active member of the parent organization;
// project invitations are intentionally handled by the organization invite flow.
type ProjectMembershipApplication interface {
	List(context.Context, string, string, string, int, string) (Page[ProjectMember], error)
	Add(context.Context, string, string, string, string, string) (ProjectMember, error)
	ChangeRole(context.Context, string, string, string, string, string) (ProjectMember, error)
	Suspend(context.Context, string, string, string, string) (ProjectMember, error)
	Reactivate(context.Context, string, string, string, string) (ProjectMember, error)
	Remove(context.Context, string, string, string, string) (ProjectMember, error)
}

type projectMembershipApplication struct {
	repository ProjectMembershipRepository
	limiter    InvitationRateLimiter
}

func NewProjectMembershipService(repository ProjectMembershipRepository, limiter InvitationRateLimiter) ProjectMembershipApplication {
	return &projectMembershipApplication{repository: repository, limiter: limiter}
}

func (s *projectMembershipApplication) List(ctx context.Context, actorUserID, organizationID, projectID string, pageSize int, pageToken string) (Page[ProjectMember], error) {
	if err := s.validateIDs(actorUserID, organizationID, projectID); err != nil {
		return Page[ProjectMember]{}, err
	}
	if err := s.enforceLimit(ctx, actorUserID, "list", projectMembershipListLimit); err != nil {
		return Page[ProjectMember]{}, err
	}
	return s.repository.ListProjectMembers(ctx, actorUserID, organizationID, projectID, pageSize, pageToken)
}

func (s *projectMembershipApplication) Add(ctx context.Context, actorUserID, organizationID, projectID, memberUserID, roleKey string) (ProjectMember, error) {
	if err := s.validateIDs(actorUserID, organizationID, projectID, memberUserID); err != nil {
		return ProjectMember{}, err
	}
	roleKey = strings.ToLower(strings.TrimSpace(roleKey))
	if !validProjectRole(roleKey) {
		return ProjectMember{}, ErrInvalidInput
	}
	if err := s.enforceLimit(ctx, actorUserID, "add", projectMembershipChangeLimit); err != nil {
		return ProjectMember{}, err
	}
	return s.repository.AddProjectMember(ctx, actorUserID, organizationID, projectID, memberUserID, roleKey)
}

func (s *projectMembershipApplication) ChangeRole(ctx context.Context, actorUserID, organizationID, projectID, memberUserID, roleKey string) (ProjectMember, error) {
	if err := s.validateIDs(actorUserID, organizationID, projectID, memberUserID); err != nil {
		return ProjectMember{}, err
	}
	roleKey = strings.ToLower(strings.TrimSpace(roleKey))
	if !validProjectRole(roleKey) {
		return ProjectMember{}, ErrInvalidInput
	}
	if err := s.enforceLimit(ctx, actorUserID, "change-role", projectMembershipChangeLimit); err != nil {
		return ProjectMember{}, err
	}
	return s.repository.ChangeProjectMemberRole(ctx, actorUserID, organizationID, projectID, memberUserID, roleKey)
}

func (s *projectMembershipApplication) Suspend(ctx context.Context, actorUserID, organizationID, projectID, memberUserID string) (ProjectMember, error) {
	return s.setStatus(ctx, actorUserID, organizationID, projectID, memberUserID, "suspended", "suspend")
}

func (s *projectMembershipApplication) Reactivate(ctx context.Context, actorUserID, organizationID, projectID, memberUserID string) (ProjectMember, error) {
	return s.setStatus(ctx, actorUserID, organizationID, projectID, memberUserID, "active", "reactivate")
}

func (s *projectMembershipApplication) Remove(ctx context.Context, actorUserID, organizationID, projectID, memberUserID string) (ProjectMember, error) {
	return s.setStatus(ctx, actorUserID, organizationID, projectID, memberUserID, "removed", "remove")
}

func (s *projectMembershipApplication) setStatus(ctx context.Context, actorUserID, organizationID, projectID, memberUserID, targetStatus, action string) (ProjectMember, error) {
	if err := s.validateIDs(actorUserID, organizationID, projectID, memberUserID); err != nil {
		return ProjectMember{}, err
	}
	if err := s.enforceLimit(ctx, actorUserID, action, projectMembershipChangeLimit); err != nil {
		return ProjectMember{}, err
	}
	return s.repository.SetProjectMemberStatus(ctx, actorUserID, organizationID, projectID, memberUserID, targetStatus)
}

func (s *projectMembershipApplication) validateIDs(ids ...string) error {
	if s == nil || s.repository == nil || s.limiter == nil {
		return fmt.Errorf("project membership service is not configured")
	}
	for _, id := range ids {
		if !IsUUID(id) {
			return ErrInvalidInput
		}
	}
	return nil
}

func (s *projectMembershipApplication) enforceLimit(ctx context.Context, actorUserID, action string, limit int) error {
	key := "mycloud:project-membership:" + action + ":" + actorUserID
	allowed, retryAfter, err := s.limiter.Allow(ctx, key, limit, projectMembershipRateWindow)
	if err != nil {
		return fmt.Errorf("check project membership rate limit: %w", err)
	}
	if !allowed {
		return &RateLimitError{RetryAfter: retryAfter}
	}
	return nil
}

func validProjectRole(roleKey string) bool {
	return roleKey == "admin" || roleKey == "developer" || roleKey == "viewer"
}

var _ ProjectMembershipApplication = (*projectMembershipApplication)(nil)
