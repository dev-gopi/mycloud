package inventory

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/quotas"
)

const testUser = "292906f7-d3f4-4a29-88a2-702663486162"
const testOrg = "292906f7-d3f4-4a29-88a2-702663486162"
const testProject = "a5306326-8ea0-4463-be50-df663301e025"
const testResource = "b5306326-8ea0-4463-be50-df663301e026"

type fakeRepo struct {
	resource                     Resource
	createErr, transitionErr     error
	createCalls, transitionCalls int
}

func (f *fakeRepo) Create(_ context.Context, u, o, p string, i CreateInput, res string) (Resource, error) {
	f.createCalls++
	if f.createErr != nil {
		return Resource{}, f.createErr
	}
	f.resource = Resource{ID: testResource, OrganizationID: o, ProjectID: p, Status: StatusPending, ReservationID: res, ResourceKey: i.ResourceKey, Quantity: i.Quantity}
	return f.resource, nil
}
func (f *fakeRepo) Get(context.Context, string, string, string, string) (Resource, error) {
	return f.resource, nil
}
func (f *fakeRepo) List(context.Context, string, string, string) ([]Resource, error) {
	return []Resource{f.resource}, nil
}
func (f *fakeRepo) Transition(_ context.Context, _, _, _, _ string, i TransitionInput) (Resource, error) {
	f.transitionCalls++
	if f.transitionErr != nil {
		return Resource{}, f.transitionErr
	}
	f.resource.Status = i.ToStatus
	return f.resource, nil
}
func (f *fakeRepo) ListEvents(context.Context, string, string, string, string) ([]LifecycleEvent, error) {
	return []LifecycleEvent{}, nil
}

type fakeQuota struct {
	reserveErr, commitErr, releaseErr       error
	reservationStatus                       string
	reserveCalls, commitCalls, releaseCalls int
}

func (f *fakeQuota) ReserveResources(context.Context, string, string, string, string, []quotas.ResourceRequest, time.Duration) (quotas.Reservation, error) {
	f.reserveCalls++
	if f.reserveErr != nil {
		return quotas.Reservation{}, f.reserveErr
	}
	status := f.reservationStatus
	if status == "" {
		status = "reserved"
	}
	return quotas.Reservation{ID: "c5306326-8ea0-4463-be50-df663301e027", Status: status}, nil
}
func (f *fakeQuota) CommitReservation(context.Context, string, string, string, string) (quotas.Reservation, error) {
	f.commitCalls++
	return quotas.Reservation{}, f.commitErr
}
func (f *fakeQuota) ReleaseReservation(context.Context, string, string, string) (quotas.Reservation, error) {
	f.releaseCalls++
	return quotas.Reservation{}, f.releaseErr
}
func (f *fakeQuota) ExpireReservations(context.Context, string, string, int) (int, error) {
	return 0, nil
}

func validCreate() CreateInput {
	return CreateInput{ResourceType: "compute.instance", ResourceKey: "compute.instances", Name: "test-vm", Provider: "libvirt", Region: "local-1", Quantity: 1, IdempotencyKey: "inventory-create-0001"}
}
func TestCreateReservesQuotaBeforeInventoryRegistration(t *testing.T) {
	repo, q := &fakeRepo{}, &fakeQuota{}
	s := NewService(repo, q)
	got, err := s.Create(context.Background(), testUser, testOrg, testProject, validCreate())
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusPending || q.reserveCalls != 1 || repo.createCalls != 1 {
		t.Fatalf("unexpected create: resource=%+v quota=%+v repo=%+v", got, q, repo)
	}
}
func TestCreateRejectsExpiredReservation(t *testing.T) {
	repo, q := &fakeRepo{}, &fakeQuota{reservationStatus: "expired"}
	s := NewService(repo, q)
	_, err := s.Create(context.Background(), testUser, testOrg, testProject, validCreate())
	if !errors.Is(err, quotas.ErrReservationNotActive) {
		t.Fatalf("error=%v, want inactive reservation", err)
	}
	if repo.createCalls != 0 || q.releaseCalls != 0 {
		t.Fatalf("expired reservation should not create resource or release again: repo=%+v quota=%+v", repo, q)
	}
}

func TestCreateDoesNotReleaseReservationWhenCommitOutcomeIsUnknown(t *testing.T) {
	repo, q := &fakeRepo{createErr: ErrOutcomeUnknown}, &fakeQuota{}
	s := NewService(repo, q)
	_, err := s.Create(context.Background(), testUser, testOrg, testProject, validCreate())
	if !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("error=%v, want unknown commit outcome", err)
	}
	if q.releaseCalls != 0 {
		t.Fatalf("ambiguous commit must preserve reservation: %+v", q)
	}
}

func TestCreateReleasesReservationWhenInventoryInsertFails(t *testing.T) {
	repo, q := &fakeRepo{createErr: errors.New("db unavailable")}, &fakeQuota{}
	s := NewService(repo, q)
	_, err := s.Create(context.Background(), testUser, testOrg, testProject, validCreate())
	if err == nil {
		t.Fatal("expected error")
	}
	if q.reserveCalls != 1 || q.releaseCalls != 1 {
		t.Fatalf("reservation not compensated: %+v", q)
	}
}
func TestActiveTransitionCommitsQuotaFirst(t *testing.T) {
	repo, q := &fakeRepo{resource: Resource{ID: testResource, Status: StatusProvisioning, ReservationID: "c5306326-8ea0-4463-be50-df663301e027"}}, &fakeQuota{}
	s := NewService(repo, q)
	_, err := s.Transition(context.Background(), testUser, testOrg, testProject, testResource, TransitionInput{ToStatus: StatusActive, ExternalResourceID: "vm-123"})
	if err != nil {
		t.Fatal(err)
	}
	if q.commitCalls != 1 || repo.transitionCalls != 1 {
		t.Fatalf("quota commit / state transition mismatch: %+v %+v", q, repo)
	}
}
func TestInvalidTransitionDoesNotTouchQuota(t *testing.T) {
	repo, q := &fakeRepo{resource: Resource{ID: testResource, Status: StatusPending, ReservationID: "c5306326-8ea0-4463-be50-df663301e027"}}, &fakeQuota{}
	s := NewService(repo, q)
	_, err := s.Transition(context.Background(), testUser, testOrg, testProject, testResource, TransitionInput{ToStatus: StatusActive})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("error=%v, want conflict", err)
	}
	if q.commitCalls != 0 || q.releaseCalls != 0 {
		t.Fatalf("quota touched for invalid transition: %+v", q)
	}
}
func TestProvisioningFailureReleasesButUpdateFailureRetainsQuota(t *testing.T) {
	repo, q := &fakeRepo{resource: Resource{ID: testResource, Status: StatusProvisioning, ReservationID: "c5306326-8ea0-4463-be50-df663301e027"}}, &fakeQuota{}
	s := NewService(repo, q)
	if _, err := s.Transition(context.Background(), testUser, testOrg, testProject, testResource, TransitionInput{ToStatus: StatusFailed, FailureReason: "provider rejected request"}); err != nil {
		t.Fatal(err)
	}
	if q.releaseCalls != 1 {
		t.Fatalf("provisioning failure should release reservation: %+v", q)
	}
	repo.resource.Status = StatusUpdating
	q.releaseCalls = 0
	if _, err := s.Transition(context.Background(), testUser, testOrg, testProject, testResource, TransitionInput{ToStatus: StatusFailed, FailureReason: "update failed"}); err != nil {
		t.Fatal(err)
	}
	if q.releaseCalls != 0 {
		t.Fatalf("update failure must preserve committed allocation: %+v", q)
	}
}

func TestDeletedStateIsWorkerOnly(t *testing.T) {
	repo, q := &fakeRepo{resource: Resource{ID: testResource, Status: StatusDeleting, ReservationID: "c5306326-8ea0-4463-be50-df663301e027"}}, &fakeQuota{}
	s := NewService(repo, q)
	_, err := s.Transition(context.Background(), testUser, testOrg, testProject, testResource, TransitionInput{ToStatus: StatusDeleted})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("error=%v, want worker-only terminal state rejection", err)
	}
	if q.releaseCalls != 0 {
		t.Fatalf("API must not release quota before provider deletion: %+v", q)
	}
}
