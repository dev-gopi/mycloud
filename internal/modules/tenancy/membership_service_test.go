package tenancy

import (
	"context"
	"errors"
	"testing"
	"time"
)

type membershipRepositoryStub struct {
	listFn       func(context.Context, string, string, int, string) (Page[OrganizationMember], error)
	changeRoleFn func(context.Context, string, string, string, string) (OrganizationMember, error)
	statusFn     func(context.Context, string, string, string, string) (OrganizationMember, error)
}

func (s membershipRepositoryStub) ListOrganizationMembers(ctx context.Context, actorID, orgID string, size int, token string) (Page[OrganizationMember], error) {
	if s.listFn == nil {
		return Page[OrganizationMember]{}, nil
	}
	return s.listFn(ctx, actorID, orgID, size, token)
}

func (s membershipRepositoryStub) ChangeOrganizationMemberRole(ctx context.Context, actorID, orgID, memberID, role string) (OrganizationMember, error) {
	if s.changeRoleFn == nil {
		return OrganizationMember{}, nil
	}
	return s.changeRoleFn(ctx, actorID, orgID, memberID, role)
}

func (s membershipRepositoryStub) SetOrganizationMemberStatus(ctx context.Context, actorID, orgID, memberID, status string) (OrganizationMember, error) {
	if s.statusFn == nil {
		return OrganizationMember{}, nil
	}
	return s.statusFn(ctx, actorID, orgID, memberID, status)
}

type membershipLimiterStub struct {
	allowed bool
	err     error
}

func (s membershipLimiterStub) Allow(context.Context, string, int, time.Duration) (bool, time.Duration, error) {
	if s.err != nil {
		return false, 0, s.err
	}
	return s.allowed, time.Second, nil
}

const (
	testActorID = "f1a9c44a-bd09-4c31-b58d-809ac6c55c5b"
	testOrgID   = "292906f7-d3f4-4a29-88a2-702663486162"
	testMember  = "a5306326-8ea0-4463-be50-df663301e025"
)

func TestMembershipServiceChangeRoleValidatesAndNormalizes(t *testing.T) {
	called := false
	service := NewMembershipService(membershipRepositoryStub{
		changeRoleFn: func(_ context.Context, actorID, orgID, memberID, role string) (OrganizationMember, error) {
			called = true
			if actorID != testActorID || orgID != testOrgID || memberID != testMember || role != "billing_admin" {
				t.Fatalf("unexpected repository arguments: %q %q %q %q", actorID, orgID, memberID, role)
			}
			return OrganizationMember{UserID: memberID, Status: "active", Roles: []string{"billing_admin"}}, nil
		},
	}, membershipLimiterStub{allowed: true})

	member, err := service.ChangeRole(context.Background(), testActorID, testOrgID, testMember, " Billing_Admin ")
	if err != nil {
		t.Fatalf("ChangeRole returned error: %v", err)
	}
	if !called || len(member.Roles) != 1 || member.Roles[0] != "billing_admin" {
		t.Fatalf("unexpected result: called=%v member=%+v", called, member)
	}
}

func TestMembershipServiceRejectsOwnerRole(t *testing.T) {
	service := NewMembershipService(membershipRepositoryStub{}, membershipLimiterStub{allowed: true})
	_, err := service.ChangeRole(context.Background(), testActorID, testOrgID, testMember, "owner")
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("error = %v, want ErrInvalidInput", err)
	}
}

func TestMembershipServiceRejectsInvalidIDs(t *testing.T) {
	service := NewMembershipService(membershipRepositoryStub{}, membershipLimiterStub{allowed: true})
	_, err := service.Suspend(context.Background(), "not-a-uuid", testOrgID, testMember)
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("error = %v, want ErrInvalidInput", err)
	}
}

func TestMembershipServiceRateLimit(t *testing.T) {
	service := NewMembershipService(membershipRepositoryStub{}, membershipLimiterStub{allowed: false})
	_, err := service.Remove(context.Background(), testActorID, testOrgID, testMember)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("error = %v, want ErrRateLimited", err)
	}
}

func TestMembershipServicePropagatesRepositoryError(t *testing.T) {
	wantErr := ErrForbidden
	service := NewMembershipService(membershipRepositoryStub{
		statusFn: func(context.Context, string, string, string, string) (OrganizationMember, error) {
			return OrganizationMember{}, wantErr
		},
	}, membershipLimiterStub{allowed: true})
	_, err := service.Suspend(context.Background(), testActorID, testOrgID, testMember)
	if !errors.Is(err, wantErr) {
		t.Fatalf("error = %v, want %v", err, wantErr)
	}
}
