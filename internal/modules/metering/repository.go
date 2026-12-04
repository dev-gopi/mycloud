package metering

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
)

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

func (r *Repository) Ingest(
	ctx context.Context,
	userID, organizationID, projectID string,
	input EventInput,
) (UsageEvent, error) {
	if r == nil || r.db == nil {
		return UsageEvent{}, ErrNotConfigured
	}
	if err := ValidateScope(userID, organizationID, projectID); err != nil {
		return UsageEvent{}, err
	}
	if ValidateMetricKey(input.MetricKey) != nil ||
		ValidateSourceIdentifier(input.SourceID) != nil ||
		ValidateSourceIdentifier(input.SourceEventID) != nil {
		return UsageEvent{}, ErrInvalidInput
	}
	metadata, err := NormalizeMetadata(input.Metadata)
	if err != nil {
		return UsageEvent{}, err
	}
	periodStart := input.PeriodStart.UTC().Truncate(time.Microsecond)
	periodEnd := input.PeriodEnd.UTC().Truncate(time.Microsecond)

	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return UsageEvent{}, fmt.Errorf("begin metering ingest transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var unit, measurementType string
	err = tx.QueryRow(ctx, `
SELECT unit, measurement_type
FROM metering.metric_catalog
WHERE metric_key = $1 AND enabled = TRUE
`, input.MetricKey).Scan(&unit, &measurementType)
	if errors.Is(err, pgx.ErrNoRows) {
		return UsageEvent{}, ErrNotFound
	}
	if err != nil {
		return UsageEvent{}, translateError("load metering metric", err)
	}

	if ValidateQuantity(input.Quantity, measurementType == MeasurementGauge) != nil ||
		ValidateEventPeriod(measurementType, periodStart, periodEnd, time.Now()) != nil {
		return UsageEvent{}, ErrInvalidInput
	}

	var event UsageEvent
	err = tx.QueryRow(ctx, `
INSERT INTO metering.usage_events (
    organization_id, project_id, metric_key, measurement_type,
    source_id, source_event_id, quantity, period_start, period_end, metadata
)
VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7::numeric, $8, $9, $10::jsonb)
ON CONFLICT (organization_id, source_id, source_event_id) DO NOTHING
RETURNING id::text, received_at
`, organizationID, projectID, input.MetricKey, measurementType,
		input.SourceID, input.SourceEventID, input.Quantity, periodStart, periodEnd, string(metadata),
	).Scan(&event.ID, &event.ReceivedAt)

	if errors.Is(err, pgx.ErrNoRows) {
		// A duplicate is acknowledged only when the existing row is visible in
		// this project and every immutable payload field matches. RLS hides an
		// event in another project, which intentionally becomes a generic conflict.
		var samePayload bool
		var existingID string
		var receivedAt time.Time
		lookupErr := tx.QueryRow(ctx, `
SELECT id::text,
       project_id = $3::uuid
       AND metric_key = $4
       AND measurement_type = $5
       AND quantity = $6::numeric
       AND period_start = $7
       AND period_end = $8
       AND metadata = $9::jsonb AS same_payload,
       received_at
FROM metering.usage_events
WHERE organization_id = $1::uuid
  AND source_id = $2
  AND source_event_id = $10
`, organizationID, input.SourceID, projectID, input.MetricKey, measurementType,
			input.Quantity, periodStart, periodEnd, string(metadata), input.SourceEventID,
		).Scan(&existingID, &samePayload, &receivedAt)
		if lookupErr != nil || !samePayload {
			return UsageEvent{}, ErrIdempotencyConflict
		}
		event.ID = existingID
		event.ReceivedAt = receivedAt
		event.Duplicate = true
	} else if err != nil {
		return UsageEvent{}, translateError("insert metering usage event", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return UsageEvent{}, fmt.Errorf("commit metering ingest transaction: %w", err)
	}
	event.OrganizationID = organizationID
	event.ProjectID = projectID
	event.MetricKey = input.MetricKey
	event.Unit = unit
	event.MeasurementType = measurementType
	event.SourceID = input.SourceID
	event.SourceEventID = input.SourceEventID
	event.Quantity = input.Quantity
	event.PeriodStart = periodStart
	event.PeriodEnd = periodEnd
	return event, nil
}

func (r *Repository) Hourly(
	ctx context.Context,
	userID, organizationID, projectID, metricKey string,
	from, to time.Time,
) (HourlyUsage, error) {
	if r == nil || r.db == nil {
		return HourlyUsage{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID, projectID) != nil ||
		ValidateMetricKey(metricKey) != nil || ValidateHourlyRange(from, to) != nil {
		return HourlyUsage{}, ErrInvalidInput
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return HourlyUsage{}, fmt.Errorf("begin metering hourly query: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var unit, measurementType string
	err = tx.QueryRow(ctx, `
SELECT unit, measurement_type
FROM metering.metric_catalog
WHERE metric_key = $1 AND enabled = TRUE
`, metricKey).Scan(&unit, &measurementType)
	if errors.Is(err, pgx.ErrNoRows) {
		return HourlyUsage{}, ErrNotFound
	}
	if err != nil {
		return HourlyUsage{}, translateError("load metering metric", err)
	}
	if measurementType != MeasurementCounter {
		return HourlyUsage{}, ErrInvalidInput
	}

	rows, err := tx.Query(ctx, `
SELECT bucket_start, event_count, quantity_total::text,
       min_quantity::text, max_quantity::text, first_event_at, last_event_at
FROM metering.usage_hourly
WHERE organization_id = $1::uuid
  AND project_id = $2::uuid
  AND metric_key = $3
  AND bucket_start >= $4
  AND bucket_start < $5
ORDER BY bucket_start
`, organizationID, projectID, metricKey, from.UTC(), to.UTC())
	if err != nil {
		return HourlyUsage{}, translateError("query hourly metering usage", err)
	}
	defer rows.Close()

	result := HourlyUsage{
		MetricKey: metricKey,
		Unit:      unit,
		From:      from.UTC(),
		To:        to.UTC(),
		Buckets:   make([]HourlyBucket, 0),
	}
	for rows.Next() {
		var bucket HourlyBucket
		if err := rows.Scan(
			&bucket.BucketStart,
			&bucket.EventCount,
			&bucket.QuantityTotal,
			&bucket.MinQuantity,
			&bucket.MaxQuantity,
			&bucket.FirstEventAt,
			&bucket.LastEventAt,
		); err != nil {
			return HourlyUsage{}, fmt.Errorf("scan hourly metering bucket: %w", err)
		}
		result.Buckets = append(result.Buckets, bucket)
	}
	if err := rows.Err(); err != nil {
		return HourlyUsage{}, fmt.Errorf("iterate hourly metering buckets: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return HourlyUsage{}, fmt.Errorf("commit metering hourly query: %w", err)
	}
	return result, nil
}

func (r *Repository) ReconcileProject(
	ctx context.Context,
	userID, organizationID, projectID string,
) ([]ReconciliationItem, error) {
	if r == nil || r.db == nil {
		return nil, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID, projectID) != nil {
		return nil, ErrInvalidInput
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return nil, fmt.Errorf("begin quota reconciliation query: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
SELECT mc.quota_resource_key,
       rc.unit,
       COALESCE(qu.allocated, 0)::bigint AS allocated,
       CASE WHEN COUNT(cu.source_id) = 0 THEN NULL ELSE SUM(cu.quantity)::text END AS observed_quantity,
       COUNT(cu.source_id)::bigint AS observed_source_count,
       MAX(cu.observed_at) AS latest_observed_at,
       CASE WHEN COUNT(cu.source_id) = 0 THEN NULL
            ELSE (SUM(cu.quantity) - COALESCE(qu.allocated, 0))::text END AS difference
FROM metering.metric_catalog mc
JOIN quotas.resource_catalog rc
  ON rc.resource_key = mc.quota_resource_key
LEFT JOIN quotas.usage qu
  ON qu.scope_type = 'project'
 AND qu.organization_id = $1::uuid
 AND qu.project_id = $2::uuid
 AND qu.resource_key = mc.quota_resource_key
LEFT JOIN metering.current_usage cu
  ON cu.organization_id = $1::uuid
 AND cu.project_id = $2::uuid
 AND cu.metric_key = mc.metric_key
WHERE mc.measurement_type = 'gauge'
  AND mc.enabled = TRUE
  AND rc.enabled = TRUE
  AND mc.quota_resource_key IS NOT NULL
GROUP BY mc.quota_resource_key, rc.unit, qu.allocated
ORDER BY mc.quota_resource_key
`, organizationID, projectID)
	if err != nil {
		return nil, translateError("query project quota reconciliation", err)
	}
	defer rows.Close()

	result := make([]ReconciliationItem, 0, 8)
	for rows.Next() {
		var item ReconciliationItem
		var observed, difference pgtype.Text
		var latestObservedAt pgtype.Timestamptz
		if err := rows.Scan(
			&item.ResourceKey,
			&item.Unit,
			&item.Allocated,
			&observed,
			&item.ObservedSourceCount,
			&latestObservedAt,
			&difference,
		); err != nil {
			return nil, fmt.Errorf("scan quota reconciliation item: %w", err)
		}
		if latestObservedAt.Valid {
			observedAt := latestObservedAt.Time.UTC()
			item.LatestObservedAt = &observedAt
		}
		if !observed.Valid {
			item.Status = "unobserved"
		} else {
			observedValue := observed.String
			differenceValue := difference.String
			item.ObservedQuantity = &observedValue
			item.Difference = &differenceValue
			differenceNumber, ok := new(big.Rat).SetString(differenceValue)
			if !ok {
				return nil, fmt.Errorf("parse numeric reconciliation difference for %s", item.ResourceKey)
			}
			if differenceNumber.Sign() == 0 {
				item.Status = "matched"
			} else {
				item.Status = "drift"
			}
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate quota reconciliation items: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit quota reconciliation query: %w", err)
	}
	return result, nil
}

func translateError(operation string, err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "42501":
			return fmt.Errorf("%s: %w", operation, ErrForbidden)
		case "23503", "23514", "22P02", "22003", "22007":
			return fmt.Errorf("%s: %w", operation, ErrInvalidInput)
		case "23505":
			return fmt.Errorf("%s: %w", operation, ErrIdempotencyConflict)
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}

var _ RepositoryApplication = (*Repository)(nil)

type RepositoryApplication interface {
	Ingest(context.Context, string, string, string, EventInput) (UsageEvent, error)
	Hourly(context.Context, string, string, string, string, time.Time, time.Time) (HourlyUsage, error)
	ReconcileProject(context.Context, string, string, string) ([]ReconciliationItem, error)
}
