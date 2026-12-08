package inventory

import (
	"context"
	"errors"
	"testing"

	"github.com/dev-gopi/mycloud/internal/modules/quotas"
)

type fakeOperationRepo struct {
	*fakeRepo
	operation  Operation
	attempts   []OperationAttempt
	listErr    error
	getErr     error
	attemptErr error
}

func (f *fakeOperationRepo) ListOperations(context.Context, string, string, string, OperationFilters) (OperationPage, error) {
	if f.listErr != nil {
		return OperationPage{}, f.listErr
	}
	return OperationPage{Items: []Operation{f.operation}}, nil
}
func (f *fakeOperationRepo) GetOperation(context.Context, string, string, string, string) (Operation, error) {
	if f.getErr != nil {
		return Operation{}, f.getErr
	}
	return f.operation, nil
}
func (f *fakeOperationRepo) ListOperationAttempts(context.Context, string, string, string, string) ([]OperationAttempt, error) {
	if f.attemptErr != nil {
		return nil, f.attemptErr
	}
	return f.attempts, nil
}

func TestValidateOperationFilters(t *testing.T) {
	got, err := ValidateOperationFilters(OperationFilters{})
	if err != nil || got.PageSize != 50 {
		t.Fatalf("defaults: got=%+v err=%v", got, err)
	}
	for _, filters := range []OperationFilters{
		{PageSize: 101}, {PageSize: -1}, {Status: "unknown"}, {PageToken: "not-a-uuid"},
	} {
		if _, err := ValidateOperationFilters(filters); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("filters %+v: err=%v, want invalid input", filters, err)
		}
	}
}

func TestRetryOperationOnlyAllowsDeadLetteredDelete(t *testing.T) {
	base := &fakeRepo{resource: Resource{ID: testResource, Status: StatusFailed}}
	repo := &fakeOperationRepo{fakeRepo: base, operation: Operation{
		ID: "d5306326-8ea0-4463-be50-df663301e028", ResourceID: testResource,
		Operation: "delete", Status: "dead_letter", ResourceStatus: StatusFailed, CanRetry: true,
	}}
	service := NewService(repo, &fakeQuota{})
	updated, err := service.RetryOperation(context.Background(), testUser, testOrg, testProject, repo.operation.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.ID != repo.operation.ID || base.transitionCalls != 1 || base.resource.Status != StatusDeleting {
		t.Fatalf("retry did not queue cleanup: operation=%+v repository=%+v", updated, base)
	}
}

func TestRetryOperationRejectsProvisionAndActiveJobs(t *testing.T) {
	for _, operation := range []Operation{
		{Operation: "provision", Status: "dead_letter", ResourceStatus: StatusFailed, CanRetry: false},
		{Operation: "delete", Status: "running", ResourceStatus: StatusDeleting, CanRetry: false},
	} {
		repo := &fakeOperationRepo{fakeRepo: &fakeRepo{resource: Resource{ID: testResource, Status: operation.ResourceStatus}}, operation: operation}
		service := NewService(repo, &fakeQuota{})
		_, err := service.RetryOperation(context.Background(), testUser, testOrg, testProject, "d5306326-8ea0-4463-be50-df663301e028")
		if !errors.Is(err, ErrOperationNotRetryable) {
			t.Errorf("operation %+v: err=%v", operation, err)
		}
		if repo.transitionCalls != 0 {
			t.Errorf("non-retryable operation was transitioned")
		}
	}
}

var _ quotas.ReservationManager = (*fakeQuota)(nil)
