package provisioning

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresStore struct{ db *pgxpool.Pool }

func NewPostgresStore(db *pgxpool.Pool) *PostgresStore { return &PostgresStore{db: db} }
func (s *PostgresStore) Claim(ctx context.Context, workerID string, batch int, lease time.Duration) ([]Job, error) {
	if s == nil || s.db == nil {
		return nil, ErrNotConfigured
	}
	if !workerIDPattern.MatchString(workerID) || batch < 1 || batch > 100 || lease < 10*time.Second || lease > time.Hour {
		return nil, ErrInvalidInput
	}
	rows, err := s.db.Query(ctx, `SELECT job_id::text,organization_id::text,project_id::text,resource_id::text,operation,attempt_count,idempotency_key,payload FROM platform.claim_provisioning_jobs($1,$2,$3)`, workerID, batch, int(lease.Seconds()))
	if err != nil {
		return nil, fmt.Errorf("claim provisioning jobs: %w", err)
	}
	defer rows.Close()
	jobs := make([]Job, 0)
	for rows.Next() {
		var job Job
		var raw []byte
		if err := rows.Scan(&job.ID, &job.OrganizationID, &job.ProjectID, &job.ResourceID, &job.Operation, &job.AttemptCount, &job.IdempotencyKey, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &job.Payload); err != nil {
			return nil, fmt.Errorf("decode provisioning job %s payload: %w", job.ID, err)
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return jobs, nil
}
func (s *PostgresStore) Finish(ctx context.Context, jobID, workerID string, result Result, operationErr error, retryable bool, retryDelay time.Duration) (string, error) {
	if s == nil || s.db == nil {
		return "", ErrNotConfigured
	}
	var externalID, failure string
	success := operationErr == nil
	if success {
		externalID = strings.TrimSpace(result.ExternalResourceID)
		if externalID == "" {
			return "", fmt.Errorf("provider returned an empty external resource id")
		}
	}
	if operationErr != nil {
		failure = operationErr.Error()
		if len(failure) > 512 {
			failure = failure[:512]
		}
	}
	var status string
	err := s.db.QueryRow(ctx, `SELECT platform.finish_provisioning_job($1::uuid,$2,$3,$4,$5,$6,$7)`, jobID, workerID, success, nullIfEmpty(externalID), nullIfEmpty(failure), retryable, maxInt(1, int(retryDelay.Seconds()))).Scan(&status)
	if err != nil {
		return "", fmt.Errorf("finish provisioning job: %w", err)
	}
	return status, nil
}
func nullIfEmpty(v string) any {
	if v == "" {
		return nil
	}
	return v
}
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
