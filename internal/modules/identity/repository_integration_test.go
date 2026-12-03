package identity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSyncAuthenticatedUserUsesColumnScopedPrivilegesIntegration(t *testing.T) {
	apiURL := os.Getenv("MYCLOUD_TEST_DATABASE_URL")
	if apiURL == "" {
		t.Skip("set MYCLOUD_TEST_DATABASE_URL to run PostgreSQL identity integration tests")
	}
	cleanupURL := os.Getenv("MYCLOUD_TEST_CLEANUP_DATABASE_URL")
	if cleanupURL == "" {
		t.Fatal("MYCLOUD_TEST_CLEANUP_DATABASE_URL is required")
	}

	ctx := context.Background()
	apiPool := openIdentityPool(t, ctx, apiURL, "mycloud_app", "mycloud_app")
	cleanupPool := openIdentityPool(t, ctx, cleanupURL, "mycloud_migrator", "mycloud_owner")

	suffix := fmt.Sprintf("%d", time.Now().UTC().UnixNano())
	profile := Profile{
		Issuer:        "https://identity.integration.invalid/" + suffix,
		Subject:       "subject-" + suffix,
		Email:         "first-" + suffix + "@example.test",
		EmailVerified: true,
		DisplayName:   "Initial Integration User",
	}

	repository := NewRepository(apiPool)
	created, err := repository.SyncAuthenticatedUser(ctx, profile)
	if err != nil {
		t.Fatalf("insert OIDC identity with column-scoped grants: %v", err)
	}
	if created.ID == "" || created.Email != profile.Email || created.Status != "active" {
		t.Fatalf("unexpected created identity: %+v", created)
	}

	// Register cleanup after the API insert; cleanup executes before pool close.
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, cleanupErr := cleanupPool.Exec(
			cleanupCtx,
			`DELETE FROM identity.users WHERE id = $1::uuid`,
			created.ID,
		); cleanupErr != nil {
			t.Errorf("cleanup integration identity: %v", cleanupErr)
		}
	})

	profile.Email = "updated-" + suffix + "@example.test"
	profile.DisplayName = "Updated Integration User"
	updated, err := repository.SyncAuthenticatedUser(ctx, profile)
	if err != nil {
		t.Fatalf("update OIDC identity with column-scoped grants: %v", err)
	}
	if updated.ID != created.ID {
		t.Fatalf("identity sync created a duplicate user: first=%s second=%s", created.ID, updated.ID)
	}
	if updated.Email != profile.Email || updated.DisplayName != profile.DisplayName {
		t.Fatalf("identity profile was not synchronized: %+v", updated)
	}

	assertIdentityPermissionDenied := func(label, query string) {
		t.Helper()
		_, execErr := apiPool.Exec(ctx, query, created.ID)
		var pgErr *pgconn.PgError
		if !errors.As(execErr, &pgErr) || pgErr.Code != "42501" {
			t.Fatalf("%s: expected SQLSTATE 42501, got %v", label, execErr)
		}
	}

	assertIdentityPermissionDenied(
		"API must not update account status",
		`UPDATE identity.users SET status = 'suspended' WHERE id = $1::uuid`,
	)
	assertIdentityPermissionDenied(
		"API must not read unrelated identity timestamps",
		`SELECT created_at FROM identity.users WHERE id = $1::uuid`,
	)
}

func openIdentityPool(
	t *testing.T,
	ctx context.Context,
	url string,
	expectedSession string,
	expectedCurrent string,
) *pgxpool.Pool {
	t.Helper()

	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("create PostgreSQL identity pool: %v", err)
	}
	t.Cleanup(pool.Close)

	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping PostgreSQL identity pool: %v", err)
	}

	var sessionUser, currentUser string
	if err := pool.QueryRow(ctx,
		`SELECT session_user::text, current_user::text`,
	).Scan(&sessionUser, &currentUser); err != nil {
		t.Fatalf("inspect PostgreSQL identity pool role: %v", err)
	}
	if sessionUser != expectedSession || currentUser != expectedCurrent {
		t.Fatalf(
			"unexpected PostgreSQL identity: session=%q current=%q; want session=%q current=%q",
			sessionUser, currentUser, expectedSession, expectedCurrent,
		)
	}
	return pool
}
