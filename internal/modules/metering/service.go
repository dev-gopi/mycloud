package metering

import (
	"context"
	"time"
)

type Service struct {
	repository RepositoryApplication
}

func NewService(repository RepositoryApplication) *Service {
	return &Service{repository: repository}
}

func (s *Service) Ingest(ctx context.Context, userID, organizationID, projectID string, input EventInput) (UsageEvent, error) {
	if s == nil || s.repository == nil {
		return UsageEvent{}, ErrNotConfigured
	}
	return s.repository.Ingest(ctx, userID, organizationID, projectID, input)
}

func (s *Service) Hourly(ctx context.Context, userID, organizationID, projectID, metricKey string, from, to time.Time) (HourlyUsage, error) {
	if s == nil || s.repository == nil {
		return HourlyUsage{}, ErrNotConfigured
	}
	return s.repository.Hourly(ctx, userID, organizationID, projectID, metricKey, from, to)
}

func (s *Service) ReconcileProject(ctx context.Context, userID, organizationID, projectID string) ([]ReconciliationItem, error) {
	if s == nil || s.repository == nil {
		return nil, ErrNotConfigured
	}
	return s.repository.ReconcileProject(ctx, userID, organizationID, projectID)
}

var _ Application = (*Service)(nil)
