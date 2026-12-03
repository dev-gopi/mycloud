package outbox

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresStore struct {
	db *pgxpool.Pool
}

func NewPostgresStore(db *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{db: db}
}

func (s *PostgresStore) Claim(ctx context.Context, workerID string, limit int, leaseDuration time.Duration) ([]Event, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("outbox store is not configured")
	}
	workerID = strings.TrimSpace(workerID)
	if workerID == "" || len(workerID) > 128 || limit < 1 || limit > 100 || leaseDuration < 10*time.Second {
		return nil, errors.New("invalid outbox claim parameters")
	}
	rows, err := s.db.Query(ctx, `
WITH candidates AS (
    SELECT id
    FROM platform.outbox_events
    WHERE aggregate_type = 'organization_invitation'
      AND (
          (status = 'pending' AND available_at <= NOW())
          OR
          (status = 'processing' AND locked_at <= NOW() - ($3 * INTERVAL '1 second'))
      )
    ORDER BY available_at, created_at, id
    FOR UPDATE SKIP LOCKED
    LIMIT $2
)
UPDATE platform.outbox_events AS e
SET status = 'processing',
    locked_at = NOW(),
    locked_by = $1,
    attempt_count = e.attempt_count + 1,
    updated_at = NOW()
FROM candidates c
WHERE e.id = c.id
RETURNING e.id::text, e.event_type, e.aggregate_type, e.aggregate_id::text,
          e.payload, COALESCE(e.secret_ciphertext, ''::bytea),
          COALESCE(e.secret_key_id, ''), e.attempt_count, e.max_attempts
`, workerID, limit, leaseDuration.Seconds())
	if err != nil {
		return nil, fmt.Errorf("claim outbox events: %w", err)
	}
	defer rows.Close()

	events := make([]Event, 0, limit)
	for rows.Next() {
		var event Event
		if err := rows.Scan(
			&event.ID,
			&event.EventType,
			&event.AggregateType,
			&event.AggregateID,
			&event.Payload,
			&event.SecretCiphertext,
			&event.SecretKeyID,
			&event.AttemptCount,
			&event.MaxAttempts,
		); err != nil {
			return nil, fmt.Errorf("scan claimed outbox event: %w", err)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate claimed outbox events: %w", err)
	}
	return events, nil
}

func (s *PostgresStore) IsCurrentInvitation(ctx context.Context, invitationID, organizationID, email string, tokenHash []byte) (bool, error) {
	if s == nil || s.db == nil {
		return false, errors.New("outbox store is not configured")
	}
	var current bool
	err := s.db.QueryRow(ctx, `
SELECT EXISTS (
    SELECT 1
    FROM tenancy.invitations i
    JOIN tenancy.organizations o ON o.id = i.organization_id
    WHERE i.id = $1::uuid
      AND i.organization_id = $2::uuid
      AND i.email = $3
      AND i.token_hash = $4
      AND i.status = 'pending'
      AND i.expires_at > NOW()
      AND o.status = 'active'
)
`, invitationID, organizationID, email, tokenHash).Scan(&current)
	if err != nil {
		return false, fmt.Errorf("check current invitation token: %w", err)
	}
	return current, nil
}

func (s *PostgresStore) MarkDelivered(ctx context.Context, eventID, workerID string) error {
	return s.updateClaim(ctx, eventID, workerID, `
UPDATE platform.outbox_events
SET status = 'delivered', delivered_at = NOW(), locked_at = NULL,
    locked_by = NULL, last_error = NULL, secret_ciphertext = NULL,
    secret_key_id = NULL, updated_at = NOW()
WHERE id = $1::uuid AND status = 'processing' AND locked_by = $2
`)
}

func (s *PostgresStore) MarkSkipped(ctx context.Context, eventID, workerID, reason string) error {
	return s.updateClaimWithReason(ctx, eventID, workerID, reason, `
UPDATE platform.outbox_events
SET status = 'skipped', locked_at = NULL, locked_by = NULL,
    last_error = $3, secret_ciphertext = NULL, secret_key_id = NULL, updated_at = NOW()
WHERE id = $1::uuid AND status = 'processing' AND locked_by = $2
`)
}

func (s *PostgresStore) MarkFailed(ctx context.Context, eventID, workerID, reason string, retryAfter time.Duration, permanent bool) error {
	if retryAfter < 0 {
		retryAfter = 0
	}
	if s == nil || s.db == nil {
		return errors.New("outbox store is not configured")
	}
	command, err := s.db.Exec(ctx, `
UPDATE platform.outbox_events
SET status = CASE WHEN $5 OR attempt_count >= max_attempts THEN 'dead' ELSE 'pending' END,
    available_at = CASE WHEN $5 OR attempt_count >= max_attempts
                        THEN available_at
                        ELSE NOW() + ($4 * INTERVAL '1 second') END,
    locked_at = NULL,
    locked_by = NULL,
    last_error = LEFT($3, 500),
    secret_ciphertext = CASE WHEN $5 OR attempt_count >= max_attempts THEN NULL ELSE secret_ciphertext END,
    secret_key_id = CASE WHEN $5 OR attempt_count >= max_attempts THEN NULL ELSE secret_key_id END,
    updated_at = NOW()
WHERE id = $1::uuid AND status = 'processing' AND locked_by = $2
`, eventID, workerID, safeError(reason), retryAfter.Seconds(), permanent)
	if err != nil {
		return fmt.Errorf("mark outbox event failed: %w", err)
	}
	if command.RowsAffected() != 1 {
		return ErrLeaseLost
	}
	return nil
}

func (s *PostgresStore) updateClaim(ctx context.Context, eventID, workerID, query string) error {
	if s == nil || s.db == nil {
		return errors.New("outbox store is not configured")
	}
	command, err := s.db.Exec(ctx, query, eventID, workerID)
	if err != nil {
		return fmt.Errorf("update outbox event: %w", err)
	}
	if command.RowsAffected() != 1 {
		return ErrLeaseLost
	}
	return nil
}

func (s *PostgresStore) updateClaimWithReason(ctx context.Context, eventID, workerID, reason, query string) error {
	if s == nil || s.db == nil {
		return errors.New("outbox store is not configured")
	}
	command, err := s.db.Exec(ctx, query, eventID, workerID, safeError(reason))
	if err != nil {
		return fmt.Errorf("update outbox event: %w", err)
	}
	if command.RowsAffected() != 1 {
		return ErrLeaseLost
	}
	return nil
}

func safeError(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "delivery_failed"
	}
	if len(value) > 500 {
		value = value[:500]
	}
	return value
}

var _ Store = (*PostgresStore)(nil)
