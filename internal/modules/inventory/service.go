package inventory

import (
	"context"
	"errors"
	"fmt"

	"github.com/dev-gopi/mycloud/internal/modules/quotas"
)

type Service struct {
	repository Repository
	quotas     quotas.ReservationManager
}

func NewService(repository Repository, quotaManager quotas.ReservationManager) *Service {
	return &Service{repository: repository, quotas: quotaManager}
}

func (s *Service) Create(ctx context.Context, userID, organizationID, projectID string, input CreateInput) (Resource, error) {
	if s == nil || s.repository == nil || s.quotas == nil {
		return Resource{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID, projectID) != nil || ValidateCreate(input) != nil {
		return Resource{}, ErrInvalidInput
	}
	reservation, err := s.quotas.ReserveResources(ctx, userID, organizationID, projectID, input.IdempotencyKey, []quotas.ResourceRequest{{ResourceKey: input.ResourceKey, Quantity: input.Quantity}}, DefaultReservationTTL)
	if err != nil {
		return Resource{}, fmt.Errorf("reserve resource quota: %w", err)
	}
	if reservation.Status == "expired" || reservation.Status == "released" {
		return Resource{}, quotas.ErrReservationNotActive
	}
	resource, err := s.repository.Create(ctx, userID, organizationID, projectID, input, reservation.ID)
	if err != nil {
		// A key collision with a different resource payload may refer to an
		// already-registered resource; never release its existing reservation.
		if errors.Is(err, ErrIdempotencyConflict) || errors.Is(err, ErrOutcomeUnknown) {
			return Resource{}, err
		}
		releaseErr := releaseQuotaReservation(ctx, s.quotas, userID, organizationID, reservation.ID)
		if releaseErr != nil {
			return Resource{}, errors.Join(fmt.Errorf("create inventory resource: %w", err), fmt.Errorf("release quota reservation: %w", releaseErr))
		}
		return Resource{}, err
	}
	return resource, nil
}
func (s *Service) Get(ctx context.Context, userID, organizationID, projectID, resourceID string) (Resource, error) {
	if s == nil || s.repository == nil {
		return Resource{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID, projectID) != nil || !uuidPattern.MatchString(resourceID) {
		return Resource{}, ErrInvalidInput
	}
	return s.repository.Get(ctx, userID, organizationID, projectID, resourceID)
}
func (s *Service) List(ctx context.Context, userID, organizationID, projectID string) ([]Resource, error) {
	if s == nil || s.repository == nil {
		return nil, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID, projectID) != nil {
		return nil, ErrInvalidInput
	}
	return s.repository.List(ctx, userID, organizationID, projectID)
}
func (s *Service) Transition(ctx context.Context, userID, organizationID, projectID, resourceID string, input TransitionInput) (Resource, error) {
	if s == nil || s.repository == nil || s.quotas == nil {
		return Resource{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID, projectID) != nil || !uuidPattern.MatchString(resourceID) {
		return Resource{}, ErrInvalidInput
	}
	if ValidateTransitionInput(input) != nil {
		return Resource{}, ErrInvalidInput
	}
	current, err := s.repository.Get(ctx, userID, organizationID, projectID, resourceID)
	if err != nil {
		return Resource{}, err
	}
	if err := ValidateTransition(current.Status, input.ToStatus); err != nil {
		return Resource{}, err
	}
	// Commit quota before publishing active; commit is idempotent and can be retried.
	if input.ToStatus == StatusActive {
		if _, err := s.quotas.CommitReservation(ctx, userID, organizationID, current.ReservationID, input.ExternalResourceID); err != nil {
			return Resource{}, fmt.Errorf("commit resource quota: %w", err)
		}
	}
	updated, err := s.repository.Transition(ctx, userID, organizationID, projectID, resourceID, input)
	if err != nil {
		return Resource{}, err
	}
	// Release after a terminal state. A failed release is recoverable by retrying
	// the same terminal transition; the reservation release operation is idempotent.
	if input.ToStatus == StatusDeleted || (input.ToStatus == StatusFailed && (current.Status == StatusPending || current.Status == StatusProvisioning)) {
		if err := releaseQuotaReservation(ctx, s.quotas, userID, organizationID, current.ReservationID); err != nil {
			return updated, fmt.Errorf("resource state changed but quota release failed; retry transition: %w", err)
		}
	}
	return updated, nil
}
func (s *Service) ListEvents(ctx context.Context, userID, organizationID, projectID, resourceID string) ([]LifecycleEvent, error) {
	if s == nil || s.repository == nil {
		return nil, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID, projectID) != nil || !uuidPattern.MatchString(resourceID) {
		return nil, ErrInvalidInput
	}
	return s.repository.ListEvents(ctx, userID, organizationID, projectID, resourceID)
}

var _ Application = (*Service)(nil)

// Expiry can win the race with a failed provisioning attempt. In that case the
// quota worker has already released the reserved quantity, so it is safe to
// treat the expired reservation as successfully compensated.
func releaseQuotaReservation(ctx context.Context, manager quotas.ReservationManager, userID, organizationID, reservationID string) error {
	reservation, err := manager.ReleaseReservation(ctx, userID, organizationID, reservationID)
	if errors.Is(err, quotas.ErrReservationNotActive) && reservation.Status == "expired" {
		return nil
	}
	return err
}
