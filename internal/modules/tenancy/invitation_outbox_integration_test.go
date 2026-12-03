package tenancy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestInvitationOutboxIntegration(t *testing.T) {
	apiURL := os.Getenv("MYCLOUD_TEST_DATABASE_URL")
	workerURL := os.Getenv("MYCLOUD_TEST_WORKER_DATABASE_URL")
	adminURL := os.Getenv("MYCLOUD_TEST_CLEANUP_DATABASE_URL")

	if apiURL == "" || workerURL == "" || adminURL == "" {
		t.Skip("set API, worker and migration test database URLs")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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

	suffixBytes := make([]byte, 8)
	if _, err := rand.Read(suffixBytes); err != nil {
		t.Fatal(err)
	}
	suffix := hex.EncodeToString(suffixBytes)
	issuer := "https://mycloud-outbox-test.invalid"
	subject := "outbox-test-" + suffix
	email := "owner-" + suffix + "@example.test"

	tx, err := apiPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var userID, inviteeUserID, organizationID string

	err = tx.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'Outbox Integration Test')
RETURNING id::text
`, issuer, subject, email).Scan(&userID)
	if err != nil {
		t.Fatalf("create fixture user: %v", err)
	}

	if err := dbscope.SetTenantContext(ctx, tx, userID, ""); err != nil {
		t.Fatalf("set organization creator context: %v", err)
	}
	err = tx.QueryRow(ctx, `
INSERT INTO tenancy.organizations (name, slug, created_by_user_id)
VALUES ($1, $2, $3::uuid)
RETURNING id::text
`, "Outbox Test "+suffix, "outbox-test-"+suffix, userID).Scan(&organizationID)
	if err != nil {
		t.Fatalf("create fixture organization: %v", err)
	}

	if err := dbscope.SetTenantContext(ctx, tx, userID, organizationID); err != nil {
		t.Fatalf("set organization tenant context: %v", err)
	}
	if _, err := tx.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (
    organization_id, user_id, status, joined_at
)
VALUES ($1::uuid, $2::uuid, 'active', NOW())
`, organizationID, userID); err != nil {
		t.Fatalf("create fixture membership: %v", err)
	}

	command, err := tx.Exec(ctx, `
INSERT INTO iam.role_bindings (
    organization_id, project_id, user_id,
    scope_type, role_id, granted_by_user_id
)
SELECT $1::uuid, NULL, $2::uuid, 'organization', id, $2::uuid
FROM iam.roles
WHERE scope_type = 'organization' AND role_key = 'owner'
`, organizationID, userID)
	if err != nil || command.RowsAffected() != 1 {
		t.Fatalf("grant fixture owner: rows=%d err=%v", command.RowsAffected(), err)
	}

	inviteeEmail := "member-" + suffix + "@example.test"
	err = tx.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'Outbox Integration Invitee')
RETURNING id::text
`, issuer, "outbox-invitee-"+suffix, inviteeEmail).Scan(&inviteeUserID)
	if err != nil {
		t.Fatalf("create verified invitee fixture: %v", err)
	}

	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit fixtures: %v", err)
	}

	// Cleanup uses the migration/owner connection.
	// Registered after the pool cleanup callbacks, so this
	// cleanup executes before any pool is closed.
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.Background(), 5*time.Second,
		)
		defer cleanupCancel()

		statements := []struct {
			name  string
			query string
			args  []any
		}{
			{
				"outbox events",
				`DELETE FROM platform.outbox_events
				 WHERE aggregate_type = 'organization_invitation'
				   AND aggregate_id IN (
				       SELECT id FROM tenancy.invitations
				       WHERE organization_id = $1::uuid
				   )`,
				[]any{organizationID},
			},
			{
				"invitations",
				`DELETE FROM tenancy.invitations WHERE organization_id = $1::uuid`,
				[]any{organizationID},
			},
			{
				"role bindings",
				`DELETE FROM iam.role_bindings WHERE organization_id = $1::uuid`,
				[]any{organizationID},
			},
			{
				"organization",
				`DELETE FROM tenancy.organizations WHERE id = $1::uuid`,
				[]any{organizationID},
			},
			{
				"invitee identity user",
				`DELETE FROM identity.users WHERE id = $1::uuid`,
				[]any{inviteeUserID},
			},
			{
				"owner identity user",
				`DELETE FROM identity.users WHERE id = $1::uuid`,
				[]any{userID},
			},
		}

		for _, statement := range statements {
			if _, err := adminPool.Exec(
				cleanupCtx, statement.query, statement.args...,
			); err != nil {
				t.Errorf("cleanup %s: %v", statement.name, err)
			}
		}
	})

	repo := NewRepository(apiPool)

	token1, hash1, err := GenerateInvitationToken()
	if err != nil {
		t.Fatal(err)
	}

	secret1 := InvitationOutboxSecret{
		KeyID: "integration-v1", Ciphertext: make([]byte, 48),
	}
	if _, err := rand.Read(secret1.Ciphertext); err != nil {
		t.Fatal(err)
	}

	created, err := repo.CreateInvitationWithOutbox(ctx, CreateInvitationParams{
		OrganizationID:  organizationID,
		InvitedByUserID: userID,
		Email:           inviteeEmail,
		RoleKey:         "member",
		TokenHash:       hash1,
		ExpiresAt:       time.Now().UTC().Add(DefaultInvitationTTL),
	}, secret1)
	if err != nil {
		t.Fatalf("create invitation with outbox: %v", err)
	}
	_ = token1

	// Outbox contents are read using the worker identity.
	var eventCount int
	if err := workerPool.QueryRow(ctx, `
SELECT COUNT(*)
FROM platform.outbox_events
WHERE aggregate_type = 'organization_invitation'
  AND aggregate_id = $1::uuid
`, created.ID).Scan(&eventCount); err != nil {
		t.Fatalf("count creation outbox events: %v", err)
	}

	var payloadEmail, eventType string
	var storedSecret []byte
	err = workerPool.QueryRow(ctx, `
SELECT payload->>'recipient_email', event_type, secret_ciphertext
FROM platform.outbox_events
WHERE aggregate_type = 'organization_invitation'
  AND aggregate_id = $1::uuid
`, created.ID).Scan(&payloadEmail, &eventType, &storedSecret)
	if err != nil {
		t.Fatalf("read creation outbox event: %v", err)
	}

	if eventCount != 1 ||
		payloadEmail != created.Email ||
		eventType != "organization.invitation.created" ||
		len(storedSecret) == 0 {
		t.Fatalf(
			"unexpected outbox state: count=%d email=%q event=%q secret_bytes=%d",
			eventCount, payloadEmail, eventType, len(storedSecret),
		)
	}

	_, hash2, err := GenerateInvitationToken()
	if err != nil {
		t.Fatal(err)
	}

	secret2 := InvitationOutboxSecret{
		KeyID: "integration-v1", Ciphertext: make([]byte, 48),
	}
	if _, err := rand.Read(secret2.Ciphertext); err != nil {
		t.Fatal(err)
	}

	resent, err := repo.ResendInvitationWithOutbox(
		ctx, userID, organizationID, created.ID, hash2,
		time.Now().UTC().Add(DefaultInvitationTTL), secret2,
	)
	if err != nil {
		t.Fatalf("resend invitation: %v", err)
	}
	if resent.ID != created.ID || resent.Status != "pending" {
		t.Fatalf("resend changed invitation identity/state: %+v", resent)
	}

	if _, err := repo.GetPendingInvitationByTokenHash(ctx, inviteeUserID, hash1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old token lookup error = %v, want ErrNotFound", err)
	}

	if found, err := repo.GetPendingInvitationByTokenHash(ctx, inviteeUserID, hash2); err != nil || found.ID != created.ID {
		t.Fatalf("new token lookup failed: invitation=%+v err=%v", found, err)
	}

	if err := workerPool.QueryRow(ctx, `
SELECT COUNT(*)
FROM platform.outbox_events
WHERE aggregate_type = 'organization_invitation'
  AND aggregate_id = $1::uuid
`, created.ID).Scan(&eventCount); err != nil {
		t.Fatal(err)
	}
	if eventCount != 2 {
		t.Fatalf("outbox event count = %d, want 2", eventCount)
	}
}
