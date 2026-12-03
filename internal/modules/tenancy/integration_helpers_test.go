package tenancy

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func openTenancyIntegrationPools(
	t *testing.T,
	ctx context.Context,
) (*pgxpool.Pool, *pgxpool.Pool) {
	t.Helper()

	apiURL := os.Getenv("MYCLOUD_TEST_DATABASE_URL")
	if apiURL == "" {
		t.Skip("set MYCLOUD_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	cleanupURL := os.Getenv("MYCLOUD_TEST_CLEANUP_DATABASE_URL")
	if cleanupURL == "" {
		t.Fatal("MYCLOUD_TEST_CLEANUP_DATABASE_URL is required")
	}

	open := func(url, expectedSession, expectedCurrent string) *pgxpool.Pool {
		t.Helper()

		pool, err := pgxpool.New(ctx, url)
		if err != nil {
			t.Fatalf("create PostgreSQL pool: %v", err)
		}
		t.Cleanup(pool.Close)

		if err := pool.Ping(ctx); err != nil {
			t.Fatalf("ping PostgreSQL: %v", err)
		}

		var sessionUser, currentUser string
		if err := pool.QueryRow(ctx,
			`SELECT session_user::text, current_user::text`,
		).Scan(&sessionUser, &currentUser); err != nil {
			t.Fatalf("inspect PostgreSQL identity: %v", err)
		}

		if sessionUser != expectedSession || currentUser != expectedCurrent {
			t.Fatalf(
				"unexpected PostgreSQL identity: session=%q current=%q; want session=%q current=%q",
				sessionUser, currentUser, expectedSession, expectedCurrent,
			)
		}

		return pool
	}

	apiPool := open(apiURL, "mycloud_app", "mycloud_app")
	cleanupPool := open(cleanupURL, "mycloud_migrator", "mycloud_owner")

	return apiPool, cleanupPool
}
