package tenancy

import (
	"context"
	"errors"
	"testing"
	"time"
)

const testProjectID = "4aaf9c37-0f76-4b74-9ea2-0c34d5edc62a"

type projectMembershipRepositoryStub struct {
	listFn       func(context.Context, string, string, string, int, string) (Page[ProjectMember], error)
	addFn        func(context.Context, string, string, string, string, string) (ProjectMember, error)
	changeRoleFn func(context.Context, string, string, string, string, string) (ProjectMember, error)
	statusFn     func(context.Context, string, string, string, string, string) (ProjectMember, error)
}

func (s projectMembershipRepositoryStub) ListProjectMembers(ctx context.Context, actorID, orgID, projectID string, size int, token string) (Page[ProjectMember], error) {
	if s.listFn != nil {
		return s.listFn(ctx, actorID, orgID, projectID, size, token)
	}
	return Page[ProjectMember]{}, nil
}
func (s projectMembershipRepositoryStub) AddProjectMember(ctx context.Context, actorID, orgID, projectID, memberID, role string) (ProjectMember, error) {
	if s.addFn != nil {
		return s.addFn(ctx, actorID, orgID, projectID, memberID, role)
	}
	return ProjectMember{}, nil
}
func (s projectMembershipRepositoryStub) ChangeProjectMemberRole(ctx context.Context, actorID, orgID, projectID, memberID, role string) (ProjectMember, error) {
	if s.changeRoleFn != nil {
		return s.changeRoleFn(ctx, actorID, orgID, projectID, memberID, role)
	}
	return ProjectMember{}, nil
}
func (s projectMembershipRepositoryStub) SetProjectMemberStatus(ctx context.Context, actorID, orgID, projectID, memberID, status string) (ProjectMember, error) {
	if s.statusFn != nil {
		return s.statusFn(ctx, actorID, orgID, projectID, memberID, status)
	}
	return ProjectMember{}, nil
}

func TestProjectMembershipServiceAddNormalizesRoleAndPassesProjectScope(t *testing.T) {
	called := false
	service := NewProjectMembershipService(projectMembershipRepositoryStub{
		addFn: func(_ context.Context, actorID, orgID, projectID, memberID, role string) (ProjectMember, error) {
			called = true
			if actorID != testActorID || orgID != testOrgID || projectID != testProjectID || memberID != testMember || role != "developer" {
				t.Fatalf("unexpected repository arguments: %q %q %q %q %q", actorID, orgID, projectID, memberID, role)
			}
			return ProjectMember{UserID: memberID, Status: "active", Roles: []string{role}}, nil
		},
	}, membershipLimiterStub{allowed: true})

	member, err := service.Add(context.Background(), testActorID, testOrgID, testProjectID, testMember, " Developer ")
	if err != nil {
		t.Fatalf("Add returned error: %v", err)
	}
	if !called || member.Status != "active" || len(member.Roles) != 1 || member.Roles[0] != "developer" {
		t.Fatalf("unexpected result: called=%v member=%+v", called, member)
	}
}

func TestProjectMembershipServiceRejectsInvalidRoleAndIDs(t *testing.T) {
	service := NewProjectMembershipService(projectMembershipRepositoryStub{}, membershipLimiterStub{allowed: true})
	if _, err := service.Add(context.Background(), testActorID, testOrgID, testProjectID, testMember, "owner"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid role error = %v, want ErrInvalidInput", err)
	}
	if _, err := service.List(context.Background(), testActorID, testOrgID, "not-a-project", 20, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid project id error = %v, want ErrInvalidInput", err)
	}
}

func TestProjectMembershipServiceRateLimitsChanges(t *testing.T) {
	service := NewProjectMembershipService(projectMembershipRepositoryStub{}, membershipLimiterStub{allowed: false})
	_, err := service.Remove(context.Background(), testActorID, testOrgID, testProjectID, testMember)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("error = %v, want ErrRateLimited", err)
	}
}

func TestProjectMembershipServicePropagatesRepositoryError(t *testing.T) {
	wantErr := ErrForbidden
	service := NewProjectMembershipService(projectMembershipRepositoryStub{
		changeRoleFn: func(context.Context, string, string, string, string, string) (ProjectMember, error) {
			return ProjectMember{}, wantErr
		},
	}, membershipLimiterStub{allowed: true})
	_, err := service.ChangeRole(context.Background(), testActorID, testOrgID, testProjectID, testMember, "viewer")
	if !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want %v", err, wantErr)
	}
}

func TestProjectMembershipServiceUsesIndependentActionRateLimitKeys(t *testing.T) {
	limiter := &recordingMembershipLimiter{allowed: true}
	service := NewProjectMembershipService(projectMembershipRepositoryStub{}, limiter)
	if _, err := service.Suspend(context.Background(), testActorID, testOrgID, testProjectID, testMember); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Reactivate(context.Background(), testActorID, testOrgID, testProjectID, testMember); err != nil {
		t.Fatal(err)
	}
	if len(limiter.keys) != 2 || limiter.keys[0] == limiter.keys[1] {
		t.Fatalf("rate limit keys = %#v, want independent suspend/reactivate keys", limiter.keys)
	}
}

type recordingMembershipLimiter struct {
	allowed bool
	keys    []string
}

func (l *recordingMembershipLimiter) Allow(_ context.Context, key string, _ int, window time.Duration) (bool, time.Duration, error) {
	l.keys = append(l.keys, key)
	if window != projectMembershipRateWindow {
		return false, 0, errors.New("unexpected project membership rate window")
	}
	return l.allowed, time.Second, nil
}
