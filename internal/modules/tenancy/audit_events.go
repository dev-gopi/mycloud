package tenancy

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// recordAuditEvent appends a tenant audit row in the caller's transaction.
// Empty targetUserID represents an account-level event without a user target.
func recordAuditEvent(ctx context.Context, tx pgx.Tx, organizationID, actorUserID, targetUserID, action string, metadata map[string]any) error {
	payload, err := json.Marshal(metadata)
	if err != nil {
		return fmt.Errorf("marshal audit metadata: %w", err)
	}
	_, err = tx.Exec(ctx, `
INSERT INTO audit.events (organization_id, actor_user_id, target_user_id, action, metadata)
VALUES ($1::uuid, $2::uuid, NULLIF($3, '')::uuid, $4, $5::jsonb)
`, organizationID, actorUserID, targetUserID, action, string(payload))
	if err != nil {
		return fmt.Errorf("append audit event %s: %w", action, err)
	}
	return nil
}
