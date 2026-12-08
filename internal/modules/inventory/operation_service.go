package inventory

import (
	"context"
	"errors"
)

var ErrOperationNotRetryable = errors.New("operation is not eligible for a manual retry")

func (s *Service) ListOperations(ctx context.Context, userID, organizationID, projectID string, filters OperationFilters) (OperationPage, error) {
	if s == nil || s.repository == nil {
		return OperationPage{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID, projectID) != nil {
		return OperationPage{}, ErrInvalidInput
	}
	filters, err := ValidateOperationFilters(filters)
	if err != nil {
		return OperationPage{}, err
	}
	repository, ok := s.repository.(OperationRepository)
	if !ok {
		return OperationPage{}, ErrNotConfigured
	}
	return repository.ListOperations(ctx, userID, organizationID, projectID, filters)
}

func (s *Service) GetOperation(ctx context.Context, userID, organizationID, projectID, operationID string) (Operation, error) {
	if s == nil || s.repository == nil {
		return Operation{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID, projectID) != nil || !uuidPattern.MatchString(operationID) {
		return Operation{}, ErrInvalidInput
	}
	repository, ok := s.repository.(OperationRepository)
	if !ok {
		return Operation{}, ErrNotConfigured
	}
	return repository.GetOperation(ctx, userID, organizationID, projectID, operationID)
}

func (s *Service) ListOperationAttempts(ctx context.Context, userID, organizationID, projectID, operationID string) ([]OperationAttempt, error) {
	if s == nil || s.repository == nil {
		return nil, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID, projectID) != nil || !uuidPattern.MatchString(operationID) {
		return nil, ErrInvalidInput
	}
	repository, ok := s.repository.(OperationRepository)
	if !ok {
		return nil, ErrNotConfigured
	}
	return repository.ListOperationAttempts(ctx, userID, organizationID, projectID, operationID)
}

// RetryOperation only retries a dead-lettered delete. Provision retries require
// a fresh quota reservation and a provider-specific recovery decision, so they
// are intentionally not exposed through this endpoint.
func (s *Service) RetryOperation(ctx context.Context, userID, organizationID, projectID, operationID string) (Operation, error) {
	if s == nil || s.repository == nil || s.quotas == nil {
		return Operation{}, ErrNotConfigured
	}
	operation, err := s.GetOperation(ctx, userID, organizationID, projectID, operationID)
	if err != nil {
		return Operation{}, err
	}
	if !operation.CanRetry || operation.Operation != "delete" || operation.Status != "dead_letter" || operation.ResourceStatus != StatusFailed {
		return Operation{}, ErrOperationNotRetryable
	}
	if _, err := s.Transition(ctx, userID, organizationID, projectID, operation.ResourceID, TransitionInput{ToStatus: StatusDeleting}); err != nil {
		return Operation{}, err
	}
	return s.GetOperation(ctx, userID, organizationID, projectID, operationID)
}

var _ OperationApplication = (*Service)(nil)
