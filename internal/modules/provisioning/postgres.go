package provisioning

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/provisioning/contract"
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

// ResolvePlacement reserves capacity before the provider call. The database
// function is serialized on the selected host row and returns the same host
// for all retries and for the corresponding delete operation.
func (s *PostgresStore) ResolvePlacement(ctx context.Context, job Job, workerID string) (*contract.Placement, error) {
	if s == nil || s.db == nil {
		return nil, ErrNotConfigured
	}
	if job.Payload.Provider != "libvirt" {
		return nil, nil
	}
	var vcpus int
	var memoryMiB, diskGiB int64
	if job.Operation == "provision" {
		var metadata struct {
			Compute struct {
				VCPUs     int   `json:"vcpus"`
				MemoryMiB int64 `json:"memory_mib"`
				DiskGiB   int64 `json:"disk_gib"`
			} `json:"compute"`
		}
		if err := json.Unmarshal(job.Payload.Metadata, &metadata); err != nil || metadata.Compute.VCPUs < 1 || metadata.Compute.MemoryMiB < 1 || metadata.Compute.DiskGiB < 1 {
			return nil, PermanentError{Err: fmt.Errorf("compute metadata does not contain valid vcpus, memory_mib and disk_gib requirements")}
		}
		vcpus, memoryMiB, diskGiB = metadata.Compute.VCPUs, metadata.Compute.MemoryMiB, metadata.Compute.DiskGiB
	}
	var found, capacityAvailable bool
	var placement contract.Placement
	err := s.db.QueryRow(ctx, `SELECT placement_found,capacity_available,COALESCE(host_id::text,''),COALESCE(region,''),COALESCE(agent_url,''),COALESCE(agent_server_name,'') FROM compute.resolve_provisioning_placement($1::uuid,$2,$3,$4,$5)`, job.ID, workerID, vcpus, memoryMiB, diskGiB).
		Scan(&found, &capacityAvailable, &placement.HostID, &placement.Region, &placement.AgentURL, &placement.ServerName)
	if err != nil {
		return nil, fmt.Errorf("resolve compute placement for job %s: %w", job.ID, err)
	}
	if !found {
		if job.Operation == "provision" && !capacityAvailable {
			return nil, ErrNoCapacity
		}
		return nil, nil
	}
	return &placement, nil
}

var _ PlacementResolver = (*PostgresStore)(nil)
