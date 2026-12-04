package quotas

import (
	"context"
	"fmt"
)

// ExpireDueReservations runs the restricted, global expiry function used by
// the background worker. The worker database role receives EXECUTE on this
// function only; it receives no direct quota-table privileges and does not
// need a tenant/user context.
func (r *Repository) ExpireDueReservations(ctx context.Context, batchSize int) (int, error) {
	if r == nil || r.db == nil {
		return 0, ErrNotConfigured
	}
	if batchSize < 1 || batchSize > 1000 {
		return 0, ErrInvalidInput
	}

	var expired int
	if err := r.db.QueryRow(ctx, `
SELECT quotas.expire_due_reservations_worker($1::integer)
`, batchSize).Scan(&expired); err != nil {
		return 0, translateError("expire due resource reservations as worker", err)
	}
	if expired < 0 || expired > batchSize {
		return 0, fmt.Errorf("expiry worker returned invalid count %d for batch size %d", expired, batchSize)
	}
	return expired, nil
}
