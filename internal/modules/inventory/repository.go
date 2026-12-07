package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresRepository struct{ db *pgxpool.Pool }

func NewRepository(db *pgxpool.Pool) *PostgresRepository { return &PostgresRepository{db: db} }

func (r *PostgresRepository) Create(ctx context.Context, userID, orgID, projectID string, input CreateInput, reservationID string) (Resource, error) {
	if r == nil || r.db == nil {
		return Resource{}, ErrNotConfigured
	}
	if ValidateScope(userID, orgID, projectID) != nil || ValidateCreate(input) != nil || !uuidPattern.MatchString(reservationID) {
		return Resource{}, ErrInvalidInput
	}
	metadata := strings.TrimSpace(string(input.Metadata))
	if metadata == "" {
		metadata = "{}"
	}
	var object map[string]json.RawMessage
	if json.Unmarshal([]byte(metadata), &object) != nil || object == nil || len(object) > 64 || len(metadata) > 16384 {
		return Resource{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, orgID)
	if err != nil {
		return Resource{}, fmt.Errorf("begin inventory create: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var enabled bool
	if err := tx.QueryRow(ctx, `SELECT enabled FROM inventory.resource_type_catalog WHERE resource_type=$1 AND quota_resource_key=$2`, input.ResourceType, input.ResourceKey).Scan(&enabled); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Resource{}, ErrInvalidInput
		}
		return Resource{}, translateError(err)
	}
	if !enabled {
		return Resource{}, ErrInvalidInput
	}
	row := tx.QueryRow(ctx, `INSERT INTO inventory.resources (organization_id,project_id,resource_type,resource_key,name,provider,region,quantity,reservation_id,idempotency_key,metadata,created_by_user_id)
 VALUES($1::uuid,$2::uuid,$3,$4,$5,$6,$7,$8,$9::uuid,$10,$11::jsonb,$12::uuid)
 ON CONFLICT (organization_id,project_id,idempotency_key) DO NOTHING
 RETURNING id::text, status, created_at, updated_at`, orgID, projectID, input.ResourceType, input.ResourceKey, input.Name, input.Provider, input.Region, input.Quantity, reservationID, input.IdempotencyKey, metadata, userID)
	var out Resource
	out.OrganizationID = orgID
	out.ProjectID = projectID
	out.ResourceType = input.ResourceType
	out.ResourceKey = input.ResourceKey
	out.Name = input.Name
	out.Provider = input.Provider
	out.Region = input.Region
	out.Quantity = input.Quantity
	out.ReservationID = reservationID
	out.Metadata = json.RawMessage(metadata)
	out.CreatedByUserID = userID
	err = row.Scan(&out.ID, &out.Status, &out.CreatedAt, &out.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		var same bool
		err = tx.QueryRow(ctx, `SELECT id::text, resource_type=$4 AND resource_key=$5 AND name=$6 AND provider=$7 AND region=$8 AND quantity=$9 AND reservation_id=$10::uuid AND metadata=$11::jsonb AS same, status, created_at, updated_at
   FROM inventory.resources WHERE organization_id=$1::uuid AND project_id=$2::uuid AND idempotency_key=$3`, orgID, projectID, input.IdempotencyKey, input.ResourceType, input.ResourceKey, input.Name, input.Provider, input.Region, input.Quantity, reservationID, metadata).Scan(&out.ID, &same, &out.Status, &out.CreatedAt, &out.UpdatedAt)
		if err != nil || !same {
			return Resource{}, ErrIdempotencyConflict
		}
	} else if err != nil {
		return Resource{}, translateError(err)
	}
	out, err = scanResource(tx.QueryRow(ctx, resourceSelect+` WHERE organization_id=$1::uuid AND project_id=$2::uuid AND id=$3::uuid`, orgID, projectID, out.ID))
	if err != nil {
		return Resource{}, translateError(err)
	}
	// Enqueue provisioning in the same transaction as resource registration.
	// The SECURITY DEFINER function is idempotent for a given resource.
	var provisioningJobID string
	if err := tx.QueryRow(ctx, `SELECT platform.enqueue_provisioning_job($1::uuid,$2::uuid,$3::uuid,$4::uuid,$5)::text`, orgID, projectID, out.ID, userID, input.IdempotencyKey).Scan(&provisioningJobID); err != nil {
		return Resource{}, translateError(err)
	}
	if provisioningJobID == "" {
		return Resource{}, fmt.Errorf("provisioning enqueue returned an empty job id")
	}
	if err := tx.Commit(ctx); err != nil {
		// A failed COMMIT response is ambiguous: PostgreSQL may have committed.
		// Keep the reservation so an idempotent retry can resolve the outcome.
		return Resource{}, fmt.Errorf("%w: %v", ErrOutcomeUnknown, err)
	}
	return out, nil
}

func (r *PostgresRepository) Get(ctx context.Context, userID, orgID, projectID, resourceID string) (Resource, error) {
	if r == nil || r.db == nil {
		return Resource{}, ErrNotConfigured
	}
	if ValidateScope(userID, orgID, projectID) != nil || !uuidPattern.MatchString(resourceID) {
		return Resource{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, orgID)
	if err != nil {
		return Resource{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	out, err := scanResource(tx.QueryRow(ctx, resourceSelect+` WHERE organization_id=$1::uuid AND project_id=$2::uuid AND id=$3::uuid`, orgID, projectID, resourceID))
	if err != nil {
		return Resource{}, translateError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Resource{}, err
	}
	return out, nil
}
func (r *PostgresRepository) List(ctx context.Context, userID, orgID, projectID string) ([]Resource, error) {
	if r == nil || r.db == nil {
		return nil, ErrNotConfigured
	}
	if ValidateScope(userID, orgID, projectID) != nil {
		return nil, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, orgID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, resourceSelect+` WHERE organization_id=$1::uuid AND project_id=$2::uuid ORDER BY created_at DESC,id DESC LIMIT 200`, orgID, projectID)
	if err != nil {
		return nil, translateError(err)
	}
	defer rows.Close()
	result := make([]Resource, 0)
	for rows.Next() {
		v, e := scanResource(rows)
		if e != nil {
			return nil, e
		}
		result = append(result, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return result, nil
}
func (r *PostgresRepository) Transition(ctx context.Context, userID, orgID, projectID, resourceID string, input TransitionInput) (Resource, error) {
	if r == nil || r.db == nil {
		return Resource{}, ErrNotConfigured
	}
	if ValidateScope(userID, orgID, projectID) != nil || !uuidPattern.MatchString(resourceID) {
		return Resource{}, ErrInvalidInput
	}
	if ValidateTransitionInput(input) != nil {
		return Resource{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, orgID)
	if err != nil {
		return Resource{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var status string
	err = tx.QueryRow(ctx, `SELECT inventory.transition_resource($1::uuid,$2::uuid,$3::uuid,$4::uuid,$5,$6,$7)`, orgID, projectID, resourceID, userID, input.ToStatus, input.ExternalResourceID, input.FailureReason).Scan(&status)
	if err != nil {
		return Resource{}, translateError(err)
	}
	out, err := scanResource(tx.QueryRow(ctx, resourceSelect+` WHERE organization_id=$1::uuid AND project_id=$2::uuid AND id=$3::uuid`, orgID, projectID, resourceID))
	if err != nil {
		return Resource{}, translateError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Resource{}, err
	}
	return out, nil
}
func (r *PostgresRepository) ListEvents(ctx context.Context, userID, orgID, projectID, resourceID string) ([]LifecycleEvent, error) {
	if r == nil || r.db == nil {
		return nil, ErrNotConfigured
	}
	if ValidateScope(userID, orgID, projectID) != nil || !uuidPattern.MatchString(resourceID) {
		return nil, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, orgID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, `SELECT id::text,resource_id::text,COALESCE(from_status,''),to_status,actor_user_id::text,COALESCE(reason,''),occurred_at FROM inventory.lifecycle_events WHERE organization_id=$1::uuid AND project_id=$2::uuid AND resource_id=$3::uuid ORDER BY occurred_at,id LIMIT 500`, orgID, projectID, resourceID)
	if err != nil {
		return nil, translateError(err)
	}
	defer rows.Close()
	result := make([]LifecycleEvent, 0)
	for rows.Next() {
		var e LifecycleEvent
		if err := rows.Scan(&e.ID, &e.ResourceID, &e.FromStatus, &e.ToStatus, &e.ActorUserID, &e.Reason, &e.OccurredAt); err != nil {
			return nil, err
		}
		result = append(result, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return result, nil
}

const resourceSelect = `SELECT id::text,organization_id::text,project_id::text,resource_type,resource_key,name,provider,region,quantity,status,COALESCE(external_resource_id,''),reservation_id::text,COALESCE(failure_reason,''),metadata,created_by_user_id::text,created_at,updated_at,deleted_at FROM inventory.resources`

type rowScanner interface{ Scan(...any) error }

func scanResource(row rowScanner) (Resource, error) {
	var v Resource
	err := row.Scan(&v.ID, &v.OrganizationID, &v.ProjectID, &v.ResourceType, &v.ResourceKey, &v.Name, &v.Provider, &v.Region, &v.Quantity, &v.Status, &v.ExternalResourceID, &v.ReservationID, &v.FailureReason, &v.Metadata, &v.CreatedByUserID, &v.CreatedAt, &v.UpdatedAt, &v.DeletedAt)
	return v, err
}
func translateError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "42501":
			return fmt.Errorf("%w: %s", ErrForbidden, pgErr.Message)
		case "P0002":
			return ErrNotFound
		case "23505":
			return ErrIdempotencyConflict
		case "P0001":
			return ErrConflict
		case "22023":
			return ErrInvalidInput
		}
	}
	return err
}

var _ Repository = (*PostgresRepository)(nil)
