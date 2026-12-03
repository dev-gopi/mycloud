package outbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresStoreClaimAndSkipIntegration(t *testing.T) {
	apiURL := os.Getenv("MYCLOUD_TEST_DATABASE_URL")
	workerURL := os.Getenv("MYCLOUD_TEST_WORKER_DATABASE_URL")
	adminURL := os.Getenv("MYCLOUD_TEST_CLEANUP_DATABASE_URL")

	if apiURL == "" || workerURL == "" || adminURL == "" {
		t.Skip("set API, worker and migration test database URLs")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	openPool := func(url string) *pgxpool.Pool {
		t.Helper()
		pool, err := pgxpool.New(ctx, url)
		if err != nil {
			t.Fatalf("create PostgreSQL pool: %v", err)
		}
		t.Cleanup(pool.Close)
		if err := pool.Ping(ctx); err != nil {
			t.Fatalf("ping PostgreSQL: %v", err)
		}
		return pool
	}

	apiPool := openPool(apiURL)
	workerPool := openPool(workerURL)
	adminPool := openPool(adminURL)

	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		t.Fatal(err)
	}

	eventID := fmtUUID(idBytes)
	payload, err := json.Marshal(map[string]string{"test": "outbox"})
	if err != nil {
		t.Fatal(err)
	}

	// API is allowed to enqueue an event.
	_, err = apiPool.Exec(ctx, `
INSERT INTO platform.outbox_events (
    id, event_type, aggregate_type, aggregate_id,
    dedupe_key, payload, available_at
)
VALUES (
    $1::uuid,
    'organization.invitation.created',
    'organization_invitation',
    $1::uuid,
    $2,
    $3::jsonb,
    TIMESTAMPTZ '1970-01-01 00:00:00+00'
)
`, eventID, "integration:"+hex.EncodeToString(idBytes), string(payload))
	if err != nil {
		t.Fatalf("insert outbox fixture as API: %v", err)
	}

	// Cleanup uses the dedicated migration/owner connection.
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.Background(), 5*time.Second,
		)
		defer cleanupCancel()

		if _, err := adminPool.Exec(
			cleanupCtx,
			`DELETE FROM platform.outbox_events WHERE id = $1::uuid`,
			eventID,
		); err != nil {
			t.Errorf("cleanup outbox fixture: %v", err)
		}
	})

	// Worker alone claims and processes the event.
	store := NewPostgresStore(workerPool)
	events, err := store.Claim(ctx, "integration-worker", 1, time.Minute)
	if err != nil {
		t.Fatalf("claim outbox event as worker: %v", err)
	}

	found := false
	for _, event := range events {
		if event.ID == eventID {
			found = true
			if event.AttemptCount != 1 {
				t.Fatalf("attempt count = %d, want 1", event.AttemptCount)
			}
		}
	}
	if !found {
		t.Fatal("inserted outbox event was not claimed")
	}

	if err := store.MarkSkipped(
		ctx, eventID, "integration-worker", "integration_skip",
	); err != nil {
		t.Fatalf("mark event skipped: %v", err)
	}

	var status string
	if err := workerPool.QueryRow(
		ctx,
		`SELECT status FROM platform.outbox_events WHERE id = $1::uuid`,
		eventID,
	).Scan(&status); err != nil {
		t.Fatalf("read event status as worker: %v", err)
	}
	if status != "skipped" {
		t.Fatalf("status = %q, want skipped", status)
	}

	// The API must not be able to mutate worker-managed events.
	_, err = apiPool.Exec(ctx, `
UPDATE platform.outbox_events
SET status = 'delivered'
WHERE id = $1::uuid
`, eventID)
	if err == nil {
		t.Fatal("API unexpectedly updated an outbox event")
	}
}

func fmtUUID(b []byte) string {
	hexValue := hex.EncodeToString(b)
	return hexValue[:8] + "-" + hexValue[8:12] + "-" +
		hexValue[12:16] + "-" + hexValue[16:20] + "-" +
		hexValue[20:]
}
