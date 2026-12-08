package inventory

import (
	"context"
	"fmt"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
)

func (r *PostgresRepository) ListOperations(ctx context.Context, userID, organizationID, projectID string, filters OperationFilters) (OperationPage, error) {
	if r == nil || r.db == nil {
		return OperationPage{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID, projectID) != nil {
		return OperationPage{}, ErrInvalidInput
	}
	filters, err := ValidateOperationFilters(filters)
	if err != nil {
		return OperationPage{}, err
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return OperationPage{}, fmt.Errorf("begin operation list transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var pageToken any
	if filters.PageToken != "" {
		pageToken = filters.PageToken
	}
	rows, err := tx.Query(ctx, operationSelect+`
WHERE j.organization_id=$1::uuid
  AND j.project_id=$2::uuid
  AND ($3::text='' OR j.status=$3)
  AND ($4::uuid IS NULL OR (j.created_at,j.id) < (
      SELECT cursor_job.created_at,cursor_job.id
        FROM inventory.provisioning_jobs cursor_job
       WHERE cursor_job.id=$4::uuid
         AND cursor_job.organization_id=$1::uuid
         AND cursor_job.project_id=$2::uuid
  ))
ORDER BY j.created_at DESC,j.id DESC
LIMIT $5`, organizationID, projectID, filters.Status, pageToken, filters.PageSize+1)
	if err != nil {
		return OperationPage{}, translateError(err)
	}
	defer rows.Close()
	items := make([]Operation, 0, filters.PageSize+1)
	for rows.Next() {
		item, scanErr := scanOperation(rows)
		if scanErr != nil {
			return OperationPage{}, scanErr
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return OperationPage{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return OperationPage{}, fmt.Errorf("commit operation list transaction: %w", err)
	}

	page := OperationPage{Items: items}
	if len(page.Items) > filters.PageSize {
		page.Items = page.Items[:filters.PageSize]
		page.NextPageToken = page.Items[len(page.Items)-1].ID
	}
	return page, nil
}

func (r *PostgresRepository) GetOperation(ctx context.Context, userID, organizationID, projectID, operationID string) (Operation, error) {
	if r == nil || r.db == nil {
		return Operation{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID, projectID) != nil || !uuidPattern.MatchString(operationID) {
		return Operation{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return Operation{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	item, err := scanOperation(tx.QueryRow(ctx, operationSelect+`
WHERE j.organization_id=$1::uuid AND j.project_id=$2::uuid AND j.id=$3::uuid`, organizationID, projectID, operationID))
	if err != nil {
		return Operation{}, translateError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Operation{}, err
	}
	return item, nil
}

func (r *PostgresRepository) ListOperationAttempts(ctx context.Context, userID, organizationID, projectID, operationID string) ([]OperationAttempt, error) {
	if r == nil || r.db == nil {
		return nil, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID, projectID) != nil || !uuidPattern.MatchString(operationID) {
		return nil, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (
    SELECT 1 FROM inventory.provisioning_jobs
     WHERE organization_id=$1::uuid AND project_id=$2::uuid AND id=$3::uuid
)`, organizationID, projectID, operationID).Scan(&exists); err != nil {
		return nil, translateError(err)
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := tx.Query(ctx, `
SELECT e.id::text,e.provisioning_job_id::text,e.resource_id::text,e.event_type,e.status,
       e.attempt_count,COALESCE(e.error_message,''),e.available_at,e.occurred_at
  FROM inventory.provisioning_job_events e
  JOIN inventory.provisioning_jobs j
    ON j.id=e.provisioning_job_id AND j.organization_id=e.organization_id AND j.project_id=e.project_id
 WHERE e.organization_id=$1::uuid AND e.project_id=$2::uuid AND e.provisioning_job_id=$3::uuid
 ORDER BY e.occurred_at DESC,e.id DESC
 LIMIT 250`, organizationID, projectID, operationID)
	if err != nil {
		return nil, translateError(err)
	}
	defer rows.Close()
	items := make([]OperationAttempt, 0)
	for rows.Next() {
		var item OperationAttempt
		if err := rows.Scan(&item.ID, &item.OperationID, &item.ResourceID, &item.EventType, &item.Status,
			&item.AttemptCount, &item.ErrorMessage, &item.AvailableAt, &item.OccurredAt); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return items, nil
}

const operationSelect = `
SELECT j.id::text,j.resource_id::text,r.name,r.resource_type,j.operation,j.status,r.status,
       j.attempt_count,j.max_attempts,j.available_at,COALESCE(j.last_error,''),
       j.created_at,j.updated_at,j.completed_at,
       (j.operation='delete' AND j.status='dead_letter' AND r.status='failed') AS can_retry
  FROM inventory.provisioning_jobs j
  JOIN inventory.resources r
    ON r.id=j.resource_id AND r.organization_id=j.organization_id AND r.project_id=j.project_id
`

func scanOperation(row interface{ Scan(...any) error }) (Operation, error) {
	var item Operation
	err := row.Scan(&item.ID, &item.ResourceID, &item.ResourceName, &item.ResourceType,
		&item.Operation, &item.Status, &item.ResourceStatus, &item.AttemptCount, &item.MaxAttempts,
		&item.AvailableAt, &item.LastError, &item.CreatedAt, &item.UpdatedAt, &item.CompletedAt, &item.CanRetry)
	return item, err
}

var _ OperationRepository = (*PostgresRepository)(nil)
