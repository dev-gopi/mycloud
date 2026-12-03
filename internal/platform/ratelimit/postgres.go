// Package ratelimit implements distributed fixed-window rate limiting backed
// by PostgreSQL. All API replicas share the same counters.
package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type Limiter interface {
	Allow(ctx context.Context, key string, limit int, window time.Duration) (allowed bool, retryAfter time.Duration, err error)
}

type Postgres struct{ db *pgxpool.Pool }

func NewPostgres(db *pgxpool.Pool) *Postgres { return &Postgres{db: db} }

func (p *Postgres) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, time.Duration, error) {
	if p == nil || p.db == nil {
		return false, 0, errors.New("rate limiter is not configured")
	}
	if key == "" || len(key) > 200 || limit < 1 || limit > 10000 || window < time.Second || window > 24*time.Hour {
		return false, 0, errors.New("invalid rate limit configuration")
	}
	windowSeconds := int64(window / time.Second)
	var count int
	var windowStart, databaseNow time.Time
	err := p.db.QueryRow(ctx, `
INSERT INTO platform.rate_limit_buckets AS current_bucket (bucket_key, window_start, request_count)
VALUES (
    $1,
    to_timestamp(floor(extract(epoch FROM clock_timestamp()) / $2::double precision) * $2::double precision),
    1
)
ON CONFLICT (bucket_key) DO UPDATE
SET window_start = EXCLUDED.window_start,
    request_count = CASE
        WHEN current_bucket.window_start = EXCLUDED.window_start
            THEN LEAST(current_bucket.request_count + 1, $3 + 1)
        ELSE 1
    END,
    updated_at = clock_timestamp()
RETURNING request_count, window_start, clock_timestamp()
`, key, windowSeconds, limit).Scan(&count, &windowStart, &databaseNow)
	if err != nil {
		return false, 0, fmt.Errorf("consume rate-limit bucket: %w", err)
	}
	if count <= limit {
		return true, 0, nil
	}
	retryAfter := windowStart.Add(window).Sub(databaseNow)
	if retryAfter < time.Second {
		retryAfter = time.Second
	}
	return false, retryAfter, nil
}
