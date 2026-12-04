package quotas

import (
	"context"
	"time"
)

type Service struct {
	repository *Repository
}

func NewService(repository *Repository) *Service {
	return &Service{repository: repository}
}

func (s *Service) List(ctx context.Context, userID, organizationID, projectID string) ([]QuotaView, error) {
	if s == nil || s.repository == nil {
		return nil, ErrNotConfigured
	}
	return s.repository.List(ctx, userID, organizationID, projectID)
}

func (s *Service) SetLimit(ctx context.Context, userID, organizationID, projectID, resourceKey string, hardLimit int64) (QuotaView, error) {
	if s == nil || s.repository == nil {
		return QuotaView{}, ErrNotConfigured
	}
	return s.repository.SetLimit(ctx, userID, organizationID, projectID, resourceKey, hardLimit)
}

func (s *Service) ReserveResources(ctx context.Context, userID, organizationID, projectID, idempotencyKey string, items []ResourceRequest, ttl time.Duration) (Reservation, error) {
	if s == nil || s.repository == nil {
		return Reservation{}, ErrNotConfigured
	}
	return s.repository.ReserveResources(ctx, userID, organizationID, projectID, idempotencyKey, items, ttl)
}

func (s *Service) CommitReservation(ctx context.Context, userID, organizationID, reservationID, externalResourceID string) (Reservation, error) {
	if s == nil || s.repository == nil {
		return Reservation{}, ErrNotConfigured
	}
	return s.repository.CommitReservation(ctx, userID, organizationID, reservationID, externalResourceID)
}

func (s *Service) ReleaseReservation(ctx context.Context, userID, organizationID, reservationID string) (Reservation, error) {
	if s == nil || s.repository == nil {
		return Reservation{}, ErrNotConfigured
	}
	return s.repository.ReleaseReservation(ctx, userID, organizationID, reservationID)
}

func (s *Service) ExpireReservations(ctx context.Context, userID, organizationID string, batchSize int) (int, error) {
	if s == nil || s.repository == nil {
		return 0, ErrNotConfigured
	}
	return s.repository.ExpireReservations(ctx, userID, organizationID, batchSize)
}

var _ Application = (*Service)(nil)
var _ ReservationManager = (*Service)(nil)
