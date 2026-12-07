package audit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
)

const (
	defaultPageSize = 50
	maxPageSize     = 100
)

var ErrInvalidFilter = errors.New("invalid audit query filter")

type Application interface {
	ListOrganizationEvents(context.Context, string, string, Filters) (Page, error)
}

type Repository struct{ db *pgxpool.Pool }

func NewRepository(db *pgxpool.Pool) *Repository { return &Repository{db: db} }

type pageCursor struct {
	OccurredAt time.Time `json:"occurred_at"`
	ID         string    `json:"id"`
}

func (r *Repository) ListOrganizationEvents(ctx context.Context, actorUserID, organizationID string, filters Filters) (Page, error) {
	if r == nil || r.db == nil {
		return Page{}, errors.New("audit repository is not configured")
	}
	if !tenancy.IsUUID(actorUserID) || !tenancy.IsUUID(organizationID) {
		return Page{}, ErrInvalidFilter
	}
	if filters.ActorUserID != "" && !tenancy.IsUUID(filters.ActorUserID) {
		return Page{}, ErrInvalidFilter
	}
	if filters.TargetUserID != "" && !tenancy.IsUUID(filters.TargetUserID) {
		return Page{}, ErrInvalidFilter
	}
	filters.Action = strings.TrimSpace(filters.Action)
	if len(filters.Action) > 128 || strings.ContainsAny(filters.Action, "\r\n\x00") {
		return Page{}, ErrInvalidFilter
	}
	if filters.From != nil && filters.To != nil && filters.From.After(*filters.To) {
		return Page{}, ErrInvalidFilter
	}

	pageSize := filters.PageSize
	if pageSize == 0 {
		pageSize = defaultPageSize
	}
	if pageSize < 1 || pageSize > maxPageSize {
		return Page{}, ErrInvalidFilter
	}
	var cursor *pageCursor
	if filters.PageToken != "" {
		parsed, err := decodeCursor(filters.PageToken)
		if err != nil {
			return Page{}, ErrInvalidFilter
		}
		cursor = &parsed
	}

	tx, err := dbscope.BeginTenantTx(ctx, r.db, actorUserID, organizationID)
	if err != nil {
		return Page{}, fmt.Errorf("begin audit history transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var cursorTime any
	var cursorID any
	if cursor != nil {
		cursorTime, cursorID = cursor.OccurredAt, cursor.ID
	}
	rows, err := tx.Query(ctx, `
WITH event_stream AS (
    SELECT e.id AS event_id, 'iam'::text AS source,
           e.organization_id, NULL::uuid AS project_id, NULL::uuid AS resource_id,
           e.actor_user_id, e.target_user_id, e.action, e.metadata, e.occurred_at
    FROM audit.events e
    WHERE e.organization_id = $1::uuid
    UNION ALL
    SELECT l.id AS event_id, 'inventory'::text AS source,
           l.organization_id, l.project_id, l.resource_id,
           l.actor_user_id, NULL::uuid AS target_user_id,
           ('resource.lifecycle.' || l.to_status)::text AS action,
           jsonb_strip_nulls(jsonb_build_object(
               'from_status', l.from_status,
               'to_status', l.to_status,
               'reason', l.reason
           )) AS metadata,
           l.occurred_at
    FROM inventory.lifecycle_events l
    WHERE l.organization_id = $1::uuid
)
SELECT event_id::text, source, organization_id::text,
       COALESCE(project_id::text, ''), COALESCE(resource_id::text, ''),
       actor_user_id::text, COALESCE(target_user_id::text, ''),
       action, metadata, occurred_at
FROM event_stream
WHERE ($2::uuid IS NULL OR actor_user_id = $2::uuid)
  AND ($3::uuid IS NULL OR target_user_id = $3::uuid)
  AND ($4::text = '' OR action = $4::text)
  AND ($5::timestamptz IS NULL OR occurred_at >= $5::timestamptz)
  AND ($6::timestamptz IS NULL OR occurred_at <= $6::timestamptz)
  AND ($7::timestamptz IS NULL OR (occurred_at, event_id) < ($7::timestamptz, $8::uuid))
ORDER BY occurred_at DESC, event_id DESC
LIMIT $9
`, organizationID, nullableUUID(filters.ActorUserID), nullableUUID(filters.TargetUserID), filters.Action,
		nullableTime(filters.From), nullableTime(filters.To), cursorTime, cursorID, pageSize+1)
	if err != nil {
		return Page{}, fmt.Errorf("query organization audit history: %w", err)
	}
	defer rows.Close()

	items := make([]Event, 0, pageSize+1)
	for rows.Next() {
		var item Event
		var metadata []byte
		if err := rows.Scan(&item.ID, &item.Source, &item.OrganizationID, &item.ProjectID, &item.ResourceID,
			&item.ActorUserID, &item.TargetUserID, &item.Action, &metadata, &item.OccurredAt); err != nil {
			return Page{}, fmt.Errorf("scan audit event: %w", err)
		}
		if len(metadata) > 0 {
			if err := json.Unmarshal(metadata, &item.Metadata); err != nil {
				return Page{}, fmt.Errorf("decode audit event metadata: %w", err)
			}
		}
		if item.Metadata == nil {
			item.Metadata = map[string]any{}
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return Page{}, fmt.Errorf("iterate audit history: %w", err)
	}
	rows.Close()
	if err := tx.Commit(ctx); err != nil {
		return Page{}, fmt.Errorf("commit audit history transaction: %w", err)
	}

	page := Page{Items: items}
	if len(items) > pageSize {
		last := items[pageSize-1]
		page.Items = items[:pageSize]
		page.NextPageToken, err = encodeCursor(pageCursor{OccurredAt: last.OccurredAt, ID: last.ID})
		if err != nil {
			return Page{}, fmt.Errorf("encode audit page cursor: %w", err)
		}
	}
	return page, nil
}

func nullableUUID(value string) any {
	if value == "" {
		return nil
	}
	return value
}
func nullableTime(value *time.Time) any {
	if value == nil {
		return nil
	}
	return value.UTC()
}

func encodeCursor(cursor pageCursor) (string, error) {
	if !tenancy.IsUUID(cursor.ID) || cursor.OccurredAt.IsZero() {
		return "", ErrInvalidFilter
	}
	payload, err := json.Marshal(cursor)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(payload), nil
}

func decodeCursor(raw string) (pageCursor, error) {
	if len(raw) > 512 {
		return pageCursor{}, ErrInvalidFilter
	}
	payload, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return pageCursor{}, ErrInvalidFilter
	}
	var cursor pageCursor
	if err := json.Unmarshal(payload, &cursor); err != nil {
		return pageCursor{}, ErrInvalidFilter
	}
	if !tenancy.IsUUID(cursor.ID) || cursor.OccurredAt.IsZero() {
		return pageCursor{}, ErrInvalidFilter
	}
	return cursor, nil
}

var _ Application = (*Repository)(nil)
