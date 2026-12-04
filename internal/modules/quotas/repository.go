package quotas

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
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

func NewRepository(db *pgxpool.Pool) *Repository { return &Repository{db: db} }

func (r *Repository) List(
	ctx context.Context,
	userID, organizationID, projectID string,
) ([]QuotaView, error) {
	if r == nil || r.db == nil {
		return nil, ErrNotConfigured
	}
	if err := ValidateScope(userID, organizationID, projectID); err != nil {
		return nil, err
	}

	var scopedProject any
	if projectID != "" {
		scopedProject = projectID
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return nil, fmt.Errorf("begin quota list transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
SELECT
    c.resource_key,
    c.unit,
    c.description,
    org_limit.hard_limit,
    project_limit.hard_limit,
    CASE
        WHEN org_limit.hard_limit IS NULL THEN NULL
        WHEN $2::uuid IS NULL THEN org_limit.hard_limit
        ELSE LEAST(org_limit.hard_limit, COALESCE(project_limit.hard_limit, org_limit.hard_limit))
    END AS effective_limit,
    CASE
        WHEN $2::uuid IS NULL AND app_private.can_read_organization_usage($1::uuid)
            THEN COALESCE(org_usage.allocated, 0)
        WHEN $2::uuid IS NOT NULL AND app_private.can_read_project_usage($1::uuid, $2::uuid)
            THEN COALESCE(project_usage.allocated, 0)
        ELSE NULL
    END AS allocated,
    CASE
        WHEN $2::uuid IS NULL AND app_private.can_read_organization_usage($1::uuid)
            THEN COALESCE(org_usage.reserved, 0)
        WHEN $2::uuid IS NOT NULL AND app_private.can_read_project_usage($1::uuid, $2::uuid)
            THEN COALESCE(project_usage.reserved, 0)
        ELSE NULL
    END AS reserved,
    CASE WHEN $2::uuid IS NOT NULL AND app_private.can_read_organization_usage($1::uuid)
        THEN COALESCE(org_usage.allocated, 0) END AS organization_allocated,
    CASE WHEN $2::uuid IS NOT NULL AND app_private.can_read_organization_usage($1::uuid)
        THEN COALESCE(org_usage.reserved, 0) END AS organization_reserved
FROM quotas.resource_catalog c
LEFT JOIN quotas.limits org_limit
  ON org_limit.scope_type = 'organization'
 AND org_limit.scope_id = $1::uuid
 AND org_limit.resource_key = c.resource_key
LEFT JOIN quotas.limits project_limit
  ON project_limit.scope_type = 'project'
 AND project_limit.scope_id = $2::uuid
 AND project_limit.organization_id = $1::uuid
 AND project_limit.resource_key = c.resource_key
LEFT JOIN quotas.usage org_usage
  ON org_usage.scope_type = 'organization'
 AND org_usage.scope_id = $1::uuid
 AND org_usage.resource_key = c.resource_key
LEFT JOIN quotas.usage project_usage
  ON project_usage.scope_type = 'project'
 AND project_usage.scope_id = $2::uuid
 AND project_usage.organization_id = $1::uuid
 AND project_usage.resource_key = c.resource_key
WHERE c.enabled = TRUE
ORDER BY c.resource_key
`, organizationID, scopedProject)
	if err != nil {
		return nil, translateError("list resource quotas", err)
	}
	defer rows.Close()

	result := make([]QuotaView, 0, 8)
	for rows.Next() {
		var item QuotaView
		var orgLimit, projectLimit, effectiveLimit pgtype.Int8
		var allocated, reserved, orgAllocated, orgReserved pgtype.Int8
		if err := rows.Scan(
			&item.ResourceKey,
			&item.Unit,
			&item.Description,
			&orgLimit,
			&projectLimit,
			&effectiveLimit,
			&allocated,
			&reserved,
			&orgAllocated,
			&orgReserved,
		); err != nil {
			return nil, fmt.Errorf("scan resource quota: %w", err)
		}
		item.OrganizationLimit = nullableInt64(orgLimit)
		item.ProjectLimit = nullableInt64(projectLimit)
		item.EffectiveLimit = nullableInt64(effectiveLimit)
		item.Allocated = nullableInt64(allocated)
		item.Reserved = nullableInt64(reserved)
		item.OrganizationAllocated = nullableInt64(orgAllocated)
		item.OrganizationReserved = nullableInt64(orgReserved)
		if item.EffectiveLimit != nil && item.Allocated != nil && item.Reserved != nil {
			remainingAfterAllocated, ok := remainingCapacity(*item.EffectiveLimit, *item.Allocated, *item.Reserved)
			if ok {
				if projectID != "" {
					// Project-local usage is not enough to calculate true available
					// capacity when the organization cap is shared by other projects.
					// Do not expose an optimistic number when org usage is not visible.
					if item.OrganizationLimit == nil || item.OrganizationAllocated == nil || item.OrganizationReserved == nil {
						result = append(result, item)
						continue
					}
					orgRemaining, orgOK := remainingCapacity(*item.OrganizationLimit, *item.OrganizationAllocated, *item.OrganizationReserved)
					if !orgOK {
						result = append(result, item)
						continue
					}
					if orgRemaining < remainingAfterAllocated {
						remainingAfterAllocated = orgRemaining
					}
				}
				item.Available = &remainingAfterAllocated
			}
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate resource quotas: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit quota list transaction: %w", err)
	}
	return result, nil
}

func (r *Repository) SetLimit(
	ctx context.Context,
	userID, organizationID, projectID, resourceKey string,
	hardLimit int64,
) (QuotaView, error) {
	if r == nil || r.db == nil {
		return QuotaView{}, ErrNotConfigured
	}
	if err := ValidateScope(userID, organizationID, projectID); err != nil {
		return QuotaView{}, err
	}
	if err := ValidateResourceKey(resourceKey); err != nil || hardLimit < 0 {
		return QuotaView{}, ErrInvalidInput
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return QuotaView{}, fmt.Errorf("begin quota update transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var enabled bool
	if err := tx.QueryRow(ctx,
		`SELECT enabled FROM quotas.resource_catalog WHERE resource_key = $1`,
		resourceKey,
	).Scan(&enabled); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return QuotaView{}, ErrNotFound
		}
		return QuotaView{}, translateError("load quota resource", err)
	}
	if !enabled {
		return QuotaView{}, ErrNotFound
	}

	scopeType := "organization"
	scopeID := organizationID
	var projectArg any
	if projectID != "" {
		scopeType = "project"
		scopeID = projectID
		projectArg = projectID
		var active bool
		err := tx.QueryRow(ctx, `
SELECT app_private.is_active_quota_project($1::uuid, $2::uuid)
`, organizationID, projectID).Scan(&active)
		if err != nil {
			return QuotaView{}, translateError("validate quota project", err)
		}
		if !active {
			return QuotaView{}, ErrNotFound
		}
	}

	var orgLimit pgtype.Int8
	err = tx.QueryRow(ctx, `
SELECT hard_limit
FROM quotas.limits
WHERE scope_type = 'organization'
  AND scope_id = $1::uuid
  AND resource_key = $2
FOR UPDATE
`, organizationID, resourceKey).Scan(&orgLimit)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return QuotaView{}, translateError("lock organization quota limit", err)
	}

	if projectID != "" {
		if !orgLimit.Valid {
			return QuotaView{}, ErrQuotaNotConfigured
		}
		if hardLimit > orgLimit.Int64 {
			return QuotaView{}, ErrInvalidInput
		}
	} else {
		var oversizedProjectLimit bool
		if err := tx.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1 FROM quotas.limits
    WHERE scope_type = 'project'
      AND organization_id = $1::uuid
      AND resource_key = $2
      AND hard_limit > $3
)
`, organizationID, resourceKey, hardLimit).Scan(&oversizedProjectLimit); err != nil {
			return QuotaView{}, translateError("check project quota overrides", err)
		}
		if oversizedProjectLimit {
			return QuotaView{}, ErrInvalidInput
		}
	}

	usageScopeType := scopeType
	usageScopeID := scopeID
	if projectID == "" {
		usageScopeType = "organization"
		usageScopeID = organizationID
	}
	var allocated, reserved int64
	// Reservation creation serializes on the organization quota-limit row
	// above. Reservation commit/release/expiry only move the total between
	// allocated and reserved (or decrease it), so a plain MVCC read is enough
	// here. The API deliberately has no UPDATE privilege on quotas.usage and
	// must not use SELECT FOR UPDATE on the accounting ledger.
	err = tx.QueryRow(ctx, `
SELECT allocated, reserved
FROM quotas.usage
WHERE scope_type = $1
  AND scope_id = $2::uuid
  AND resource_key = $3
`, usageScopeType, usageScopeID, resourceKey).Scan(&allocated, &reserved)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return QuotaView{}, translateError("read quota usage", err)
	}
	if allocated > hardLimit || reserved > hardLimit-allocated {
		return QuotaView{}, ErrLimitBelowUsage
	}

	_, err = tx.Exec(ctx, `
INSERT INTO quotas.limits (
    organization_id, scope_type, scope_id, project_id,
    resource_key, hard_limit, created_by_user_id, updated_by_user_id
)
VALUES ($1::uuid, $2, $3::uuid, $4::uuid, $5, $6, $7::uuid, $7::uuid)
ON CONFLICT (scope_type, scope_id, resource_key)
DO UPDATE SET
    hard_limit = EXCLUDED.hard_limit,
    updated_by_user_id = EXCLUDED.updated_by_user_id,
    updated_at = statement_timestamp()
`, organizationID, scopeType, scopeID, projectArg, resourceKey, hardLimit, userID)
	if err != nil {
		return QuotaView{}, translateError("set quota limit", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return QuotaView{}, fmt.Errorf("commit quota update transaction: %w", err)
	}

	views, err := r.List(ctx, userID, organizationID, projectID)
	if err != nil {
		return QuotaView{}, err
	}
	for _, view := range views {
		if view.ResourceKey == resourceKey {
			return view, nil
		}
	}
	return QuotaView{}, ErrNotFound
}

func (r *Repository) ReserveResources(
	ctx context.Context,
	userID, organizationID, projectID, idempotencyKey string,
	items []ResourceRequest,
	ttl time.Duration,
) (Reservation, error) {
	if r == nil || r.db == nil {
		return Reservation{}, ErrNotConfigured
	}
	if err := ValidateScope(userID, organizationID, projectID); err != nil || projectID == "" {
		return Reservation{}, ErrInvalidInput
	}
	if err := ValidateIdempotencyKey(idempotencyKey); err != nil {
		return Reservation{}, err
	}
	if err := ValidateReservationTTL(ttl); err != nil {
		return Reservation{}, err
	}
	normalized, err := NormalizeResourceRequests(items)
	if err != nil {
		return Reservation{}, err
	}
	payload, err := json.Marshal(normalized)
	if err != nil {
		return Reservation{}, fmt.Errorf("encode reservation request: %w", err)
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return Reservation{}, fmt.Errorf("begin resource reservation transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var reservationID string
	err = tx.QueryRow(ctx, `
SELECT quotas.reserve_resources(
    $1::uuid, $2::uuid, $3::uuid, $4, $5::jsonb, $6::integer
)::text
`, organizationID, projectID, userID, idempotencyKey, string(payload), int(math.Ceil(ttl.Seconds()))).Scan(&reservationID)
	if err != nil {
		return Reservation{}, translateError("reserve project resources", err)
	}
	reservation, err := loadReservation(ctx, tx, reservationID, organizationID)
	if err != nil {
		return Reservation{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Reservation{}, fmt.Errorf("commit resource reservation transaction: %w", err)
	}
	return reservation, nil
}

func (r *Repository) CommitReservation(
	ctx context.Context,
	userID, organizationID, reservationID, externalResourceID string,
) (Reservation, error) {
	if r == nil || r.db == nil {
		return Reservation{}, ErrNotConfigured
	}
	if err := ValidateScope(userID, organizationID, ""); err != nil || !isUUID(reservationID) {
		return Reservation{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return Reservation{}, fmt.Errorf("begin reservation commit transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var status string
	err = tx.QueryRow(ctx, `
SELECT quotas.commit_reservation($1::uuid, $2::uuid, $3::uuid, NULLIF($4, ''))
`, organizationID, reservationID, userID, externalResourceID).Scan(&status)
	if err != nil {
		return Reservation{}, translateError("commit resource reservation", err)
	}
	reservation, err := loadReservation(ctx, tx, reservationID, organizationID)
	if err != nil {
		return Reservation{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Reservation{}, fmt.Errorf("commit reservation state transaction: %w", err)
	}
	if status == "expired" {
		return reservation, ErrReservationExpired
	}
	if status != "committed" {
		return reservation, ErrReservationNotActive
	}
	return reservation, nil
}

func (r *Repository) ReleaseReservation(
	ctx context.Context,
	userID, organizationID, reservationID string,
) (Reservation, error) {
	if r == nil || r.db == nil {
		return Reservation{}, ErrNotConfigured
	}
	if err := ValidateScope(userID, organizationID, ""); err != nil || !isUUID(reservationID) {
		return Reservation{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return Reservation{}, fmt.Errorf("begin reservation release transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var status string
	err = tx.QueryRow(ctx, `
SELECT quotas.release_reservation($1::uuid, $2::uuid, $3::uuid)
`, organizationID, reservationID, userID).Scan(&status)
	if err != nil {
		return Reservation{}, translateError("release resource reservation", err)
	}
	reservation, err := loadReservation(ctx, tx, reservationID, organizationID)
	if err != nil {
		return Reservation{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Reservation{}, fmt.Errorf("commit reservation release transaction: %w", err)
	}
	if status != "released" {
		return reservation, ErrReservationNotActive
	}
	return reservation, nil
}

func (r *Repository) ExpireReservations(
	ctx context.Context,
	userID, organizationID string,
	batchSize int,
) (int, error) {
	if r == nil || r.db == nil {
		return 0, ErrNotConfigured
	}
	if err := ValidateScope(userID, organizationID, ""); err != nil || batchSize < 1 || batchSize > 1000 {
		return 0, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return 0, fmt.Errorf("begin reservation expiry transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var expired int
	if err := tx.QueryRow(ctx, `
SELECT quotas.expire_reservations($1::uuid, $2::uuid, $3::integer)
`, organizationID, userID, batchSize).Scan(&expired); err != nil {
		return 0, translateError("expire resource reservations", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit reservation expiry transaction: %w", err)
	}
	return expired, nil
}

func loadReservation(ctx context.Context, tx pgx.Tx, id, organizationID string) (Reservation, error) {
	var item Reservation
	err := tx.QueryRow(ctx, `
SELECT id::text, organization_id::text, project_id::text,
       created_by_user_id::text, idempotency_key, status, expires_at,
       COALESCE(external_resource_id, '')
FROM quotas.reservation_groups
WHERE id = $1::uuid AND organization_id = $2::uuid
`, id, organizationID).Scan(
		&item.ID, &item.OrganizationID, &item.ProjectID,
		&item.CreatedByUserID, &item.IdempotencyKey, &item.Status,
		&item.ExpiresAt, &item.ExternalResourceID,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Reservation{}, ErrNotFound
	}
	if err != nil {
		return Reservation{}, translateError("load resource reservation", err)
	}
	rows, err := tx.Query(ctx, `
SELECT resource_key, quantity
FROM quotas.reservation_items
WHERE reservation_id = $1::uuid
ORDER BY resource_key
`, id)
	if err != nil {
		return Reservation{}, translateError("load resource reservation items", err)
	}
	defer rows.Close()
	item.Items = make([]ResourceRequest, 0, 4)
	for rows.Next() {
		var resource ResourceRequest
		if err := rows.Scan(&resource.ResourceKey, &resource.Quantity); err != nil {
			return Reservation{}, fmt.Errorf("scan resource reservation item: %w", err)
		}
		item.Items = append(item.Items, resource)
	}
	if err := rows.Err(); err != nil {
		return Reservation{}, fmt.Errorf("iterate resource reservation items: %w", err)
	}
	return item, nil
}

func remainingCapacity(limit, allocated, reserved int64) (int64, bool) {
	if limit < 0 || allocated < 0 || reserved < 0 || allocated > limit {
		return 0, false
	}
	remaining := limit - allocated
	if reserved > remaining {
		return 0, false
	}
	return remaining - reserved, true
}

func nullableInt64(value pgtype.Int8) *int64 {
	if !value.Valid {
		return nil
	}
	v := value.Int64
	return &v
}

func translateError(operation string, err error) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case pgErr.Code == "42501":
			return fmt.Errorf("%s: %w", operation, ErrForbidden)
		case pgErr.Code == "P0002":
			return fmt.Errorf("%s: %w", operation, ErrNotFound)
		case pgErr.Code == "23505" && strings.Contains(pgErr.Message, "idempotency"):
			return fmt.Errorf("%s: %w", operation, ErrIdempotencyConflict)
		case pgErr.Code == "P0001" && strings.Contains(pgErr.Message, "quota_not_configured"):
			return fmt.Errorf("%s: %w", operation, ErrQuotaNotConfigured)
		case pgErr.Code == "P0001" && strings.Contains(pgErr.Message, "quota_exceeded"):
			return fmt.Errorf("%s: %w", operation, ErrQuotaExceeded)
		case pgErr.Code == "22023" || pgErr.Code == "22003" || pgErr.Code == "22P02":
			return fmt.Errorf("%s: %w", operation, ErrInvalidInput)
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}

func isUUID(value string) bool { return uuidPattern.MatchString(value) }

var _ Application = (*Repository)(nil)
var _ ReservationManager = (*Repository)(nil)
