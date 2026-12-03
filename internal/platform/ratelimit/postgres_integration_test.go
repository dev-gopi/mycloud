package ratelimit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresLimiterIntegration(t *testing.T) {
	databaseURL := os.Getenv("MYCLOUD_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set MYCLOUD_TEST_DATABASE_URL to run PostgreSQL rate-limit integration tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		t.Fatalf("create PostgreSQL pool: %v", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	suffixBytes := make([]byte, 8)
	if _, err := rand.Read(suffixBytes); err != nil {
		t.Fatal(err)
	}
	key := "ratelimit-integration-" + hex.EncodeToString(suffixBytes)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cleanupCancel()
		_, _ = pool.Exec(cleanupCtx, `DELETE FROM platform.rate_limit_buckets WHERE bucket_key = $1`, key)
	})

	limiter := NewPostgres(pool)
	allowed, _, err := limiter.Allow(ctx, key, 1, time.Minute)
	if err != nil || !allowed {
		t.Fatalf("first request allowed=%v err=%v; want allowed", allowed, err)
	}
	allowed, retryAfter, err := limiter.Allow(ctx, key, 1, time.Minute)
	if err != nil || allowed {
		t.Fatalf("second request allowed=%v err=%v; want denied", allowed, err)
	}
	if retryAfter <= 0 || retryAfter > time.Minute {
		t.Fatalf("retryAfter = %s, want within (0, 1m]", retryAfter)
	}
}
