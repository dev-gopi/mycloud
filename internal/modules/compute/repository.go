package compute

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PostgresRepository struct{ db *pgxpool.Pool }

func NewRepository(db *pgxpool.Pool) *PostgresRepository { return &PostgresRepository{db: db} }

const hostSelect = `
SELECT h.id::text,h.organization_id::text,h.name,h.region,h.agent_url,h.agent_server_name,
       CASE WHEN h.status='online' AND (h.last_heartbeat_at IS NULL OR h.last_heartbeat_at < statement_timestamp()-interval '90 seconds') THEN 'offline' ELSE h.status END,
       h.last_heartbeat_at,h.created_at,h.updated_at,
       c.total_vcpus,c.available_vcpus,c.total_memory_mib,c.available_memory_mib,
       c.total_disk_gib,c.available_disk_gib,c.reported_at
FROM compute.hosts h
LEFT JOIN compute.host_capacity_snapshots c ON c.host_id=h.id
`

func (r *PostgresRepository) Register(ctx context.Context, userID, organizationID string, input RegisterHostInput, tokenHash []byte) (Host, error) {
	if r == nil || r.db == nil {
		return Host{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID) != nil || ValidateRegisterHostInput(input) != nil || len(tokenHash) != 32 {
		return Host{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return Host{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO compute.hosts(organization_id,name,region,agent_url,agent_server_name,credential_hash,created_by_user_id)
VALUES($1::uuid,$2,$3,$4,$5,$6,$7::uuid) RETURNING id::text`, organizationID, input.Name, input.Region, input.AgentURL, input.ServerName, tokenHash, userID).Scan(&id)
	if err != nil {
		return Host{}, translateError(err)
	}
	host, err := scanHost(tx.QueryRow(ctx, hostSelect+` WHERE h.organization_id=$1::uuid AND h.id=$2::uuid`, organizationID, id))
	if err != nil {
		return Host{}, translateError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Host{}, err
	}
	return host, nil
}

func (r *PostgresRepository) List(ctx context.Context, userID, organizationID string) ([]Host, error) {
	if r == nil || r.db == nil {
		return nil, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID) != nil {
		return nil, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, hostSelect+` WHERE h.organization_id=$1::uuid ORDER BY h.created_at DESC,h.id`, organizationID)
	if err != nil {
		return nil, translateError(err)
	}
	defer rows.Close()
	items := make([]Host, 0)
	for rows.Next() {
		h, e := scanHost(rows)
		if e != nil {
			return nil, e
		}
		items = append(items, h)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return items, nil
}

func (r *PostgresRepository) Get(ctx context.Context, userID, organizationID, hostID string) (Host, error) {
	if r == nil || r.db == nil {
		return Host{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID) != nil || !uuidPattern.MatchString(hostID) {
		return Host{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return Host{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	host, err := scanHost(tx.QueryRow(ctx, hostSelect+` WHERE h.organization_id=$1::uuid AND h.id=$2::uuid`, organizationID, hostID))
	if err != nil {
		return Host{}, translateError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Host{}, err
	}
	return host, nil
}

func (r *PostgresRepository) SetStatus(ctx context.Context, userID, organizationID, hostID, status string) (Host, error) {
	if r == nil || r.db == nil {
		return Host{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID) != nil || !uuidPattern.MatchString(hostID) || ValidateSetHostStatus(SetHostStatusInput{Status: status}) != nil {
		return Host{}, ErrInvalidInput
	}
	tx, err := dbscope.BeginTenantTx(ctx, r.db, userID, organizationID)
	if err != nil {
		return Host{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	command, err := tx.Exec(ctx, `UPDATE compute.hosts SET status=$3,updated_at=statement_timestamp() WHERE organization_id=$1::uuid AND id=$2::uuid`, organizationID, hostID, status)
	if err != nil {
		return Host{}, translateError(err)
	}
	if command.RowsAffected() != 1 {
		return Host{}, ErrNotFound
	}
	host, err := scanHost(tx.QueryRow(ctx, hostSelect+` WHERE h.organization_id=$1::uuid AND h.id=$2::uuid`, organizationID, hostID))
	if err != nil {
		return Host{}, translateError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Host{}, err
	}
	return host, nil
}

func (r *PostgresRepository) Heartbeat(ctx context.Context, hostID string, tokenHash []byte, capacity Capacity) error {
	if r == nil || r.db == nil {
		return ErrNotConfigured
	}
	if !uuidPattern.MatchString(hostID) || len(tokenHash) != 32 || ValidateCapacity(capacity) != nil {
		return ErrInvalidInput
	}
	var accepted bool
	err := r.db.QueryRow(ctx, `SELECT compute.report_host_heartbeat($1::uuid,$2,$3,$4,$5,$6,$7,$8)`, hostID, tokenHash,
		capacity.TotalVCPUs, capacity.AvailableVCPUs, capacity.TotalMemoryMiB, capacity.AvailableMemoryMiB,
		capacity.TotalDiskGiB, capacity.AvailableDiskGiB).Scan(&accepted)
	if err != nil {
		return fmt.Errorf("report compute host heartbeat: %w", err)
	}
	if !accepted {
		return ErrUnauthorized
	}
	return nil
}

type rowScanner interface{ Scan(...any) error }

func scanHost(row rowScanner) (Host, error) {
	var h Host
	var last *time.Time
	var totalCPU, availableCPU *int
	var totalMem, availableMem, totalDisk, availableDisk *int64
	var reportedAt *time.Time
	err := row.Scan(&h.ID, &h.OrganizationID, &h.Name, &h.Region, &h.AgentURL, &h.ServerName, &h.Status, &last, &h.CreatedAt, &h.UpdatedAt,
		&totalCPU, &availableCPU, &totalMem, &availableMem, &totalDisk, &availableDisk, &reportedAt)
	if err != nil {
		return Host{}, err
	}
	h.LastHeartbeatAt = last
	if totalCPU != nil && availableCPU != nil && totalMem != nil && availableMem != nil && totalDisk != nil && availableDisk != nil {
		h.Capacity = &Capacity{TotalVCPUs: *totalCPU, AvailableVCPUs: *availableCPU, TotalMemoryMiB: *totalMem, AvailableMemoryMiB: *availableMem, TotalDiskGiB: *totalDisk, AvailableDiskGiB: *availableDisk}
		if reportedAt != nil {
			h.Capacity.ReportedAt = *reportedAt
		}
	}
	return h, nil
}

func translateError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code {
		case "42501":
			return ErrForbidden
		case "23505":
			return ErrConflict
		case "P0002":
			return ErrNotFound
		case "P0001":
			return ErrConflict
		case "22023":
			return ErrInvalidInput
		}
	}
	return err
}

var _ Repository = (*PostgresRepository)(nil)
