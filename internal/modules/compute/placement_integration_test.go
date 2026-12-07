package compute_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/compute"
	"github.com/dev-gopi/mycloud/internal/modules/inventory"
	"github.com/dev-gopi/mycloud/internal/modules/provisioning"
	"github.com/dev-gopi/mycloud/internal/modules/provisioning/contract"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestComputePlacementCapacityReservationIntegration verifies registration,
// credentialed heartbeat, tenant-scoped host reads, worker placement, sticky
// reservations and concurrent capacity protection against a real PostgreSQL DB.
func TestComputePlacementCapacityReservationIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	apiURL := os.Getenv("MYCLOUD_TEST_DATABASE_URL")
	workerURL := os.Getenv("MYCLOUD_TEST_WORKER_DATABASE_URL")
	cleanupURL := os.Getenv("MYCLOUD_TEST_CLEANUP_DATABASE_URL")
	if apiURL == "" || workerURL == "" {
		t.Skip("set MYCLOUD_TEST_DATABASE_URL and MYCLOUD_TEST_WORKER_DATABASE_URL to run compute placement integration tests")
	}
	if cleanupURL == "" {
		t.Fatal("MYCLOUD_TEST_CLEANUP_DATABASE_URL is required")
	}
	open := func(databaseURL string) *pgxpool.Pool {
		t.Helper()
		config, err := pgxpool.ParseConfig(databaseURL)
		if err != nil {
			t.Fatalf("parse database URL: %v", err)
		}
		config.MaxConns = 6
		pool, err := pgxpool.NewWithConfig(ctx, config)
		if err != nil {
			t.Fatalf("open PostgreSQL pool: %v", err)
		}
		if err := pool.Ping(ctx); err != nil {
			pool.Close()
			t.Fatalf("ping PostgreSQL: %v", err)
		}
		t.Cleanup(pool.Close)
		return pool
	}
	apiPool, workerPool, cleanupPool := open(apiURL), open(workerURL), open(cleanupURL)

	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	suffix := hex.EncodeToString(random)
	var userID string
	if err := apiPool.QueryRow(ctx, `
INSERT INTO identity.users(issuer,subject,email,email_verified,display_name)
VALUES($1,$2,$3,TRUE,'Compute Placement Integration Owner') RETURNING id::text`,
		"https://compute-test.invalid", "compute-owner-"+suffix, "compute-owner-"+suffix+"@example.test").Scan(&userID); err != nil {
		t.Fatalf("create test identity: %v", err)
	}
	tenantRepository := tenancy.NewRepository(apiPool)
	org, err := tenantRepository.CreateOrganization(ctx, userID, "Compute Test "+suffix, "compute-test-"+suffix)
	if err != nil {
		t.Fatalf("create test organization: %v", err)
	}
	project, err := tenantRepository.CreateProject(ctx, userID, org.ID, "Compute Project", "compute-project-"+suffix)
	if err != nil {
		t.Fatalf("create test project: %v", err)
	}
	var otherUserID string
	if err := apiPool.QueryRow(ctx, `
INSERT INTO identity.users(issuer,subject,email,email_verified,display_name)
VALUES($1,$2,$3,TRUE,'Compute Placement Isolation Owner') RETURNING id::text`,
		"https://compute-test.invalid", "compute-isolation-owner-"+suffix, "compute-isolation-owner-"+suffix+"@example.test").Scan(&otherUserID); err != nil {
		t.Fatalf("create second test identity: %v", err)
	}
	otherOrg, err := tenantRepository.CreateOrganization(ctx, otherUserID, "Compute Isolation "+suffix, "compute-isolation-"+suffix)
	if err != nil {
		t.Fatalf("create second test organization: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM iam.role_bindings WHERE organization_id=$1::uuid`, org.ID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM compute.host_capacity_reservations WHERE organization_id=$1::uuid`, org.ID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM compute.hosts WHERE organization_id=$1::uuid`, org.ID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM tenancy.projects WHERE organization_id=$1::uuid`, org.ID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM tenancy.organizations WHERE id=$1::uuid`, org.ID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM iam.role_bindings WHERE organization_id=$1::uuid`, otherOrg.ID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM tenancy.organizations WHERE id=$1::uuid`, otherOrg.ID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM identity.users WHERE id=$1::uuid`, userID)
		_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM identity.users WHERE id=$1::uuid`, otherUserID)
	})

	computeRepository := compute.NewRepository(apiPool)
	computeService := compute.NewService(computeRepository)
	registration, err := computeService.Register(ctx, userID, org.ID, compute.RegisterHostInput{
		Name: "compute-01", Region: "local-1", AgentURL: "https://compute-01.internal:9443", ServerName: "compute-01.internal",
	})
	if err != nil {
		t.Fatalf("register compute host: %v", err)
	}
	capacity := compute.Capacity{
		TotalVCPUs: 8, AvailableVCPUs: 8,
		TotalMemoryMiB: 16384, AvailableMemoryMiB: 16384,
		TotalDiskGiB: 500, AvailableDiskGiB: 500,
	}
	if err := computeService.Heartbeat(ctx, registration.Host.ID, registration.EnrollmentToken, capacity); err != nil {
		t.Fatalf("report initial host heartbeat: %v", err)
	}
	hosts, err := computeService.List(ctx, userID, org.ID)
	if err != nil || len(hosts) != 1 || hosts[0].Status != compute.HostOnline || hosts[0].Capacity == nil {
		t.Fatalf("registered host not visible as online with capacity: hosts=%+v err=%v", hosts, err)
	}
	otherHosts, err := computeService.List(ctx, otherUserID, otherOrg.ID)
	if err != nil || len(otherHosts) != 0 {
		t.Fatalf("compute host leaked across organizations: hosts=%+v err=%v", otherHosts, err)
	}

	inventoryRepository := inventory.NewRepository(apiPool)
	for i := 0; i < 2; i++ {
		key := fmt.Sprintf("compute-placement-%s-%d", suffix, i)
		var reservationID string
		if err := cleanupPool.QueryRow(ctx, `
INSERT INTO quotas.reservation_groups(
 organization_id,project_id,created_by_user_id,idempotency_key,request_payload,status,expires_at
) VALUES($1::uuid,$2::uuid,$3::uuid,$4,'[{"resource_key":"compute.instances","quantity":1}]'::jsonb,
 'reserved',statement_timestamp()+interval '15 minutes') RETURNING id::text`,
			org.ID, project.ID, userID, "quota-"+key).Scan(&reservationID); err != nil {
			t.Fatalf("create test quota reservation %d: %v", i, err)
		}
		metadata, _ := json.Marshal(map[string]any{"compute": map[string]any{"vcpus": 5, "memory_mib": 4096, "disk_gib": 20, "image": "ubuntu-24.04-server.qcow2"}})
		_, err = inventoryRepository.Create(ctx, userID, org.ID, project.ID, inventory.CreateInput{
			ResourceType: "compute.instance", ResourceKey: "compute.instances", Name: fmt.Sprintf("placement-vm-%d", i),
			Provider: "libvirt", Region: "local-1", Quantity: 1,
			IdempotencyKey: key, Metadata: metadata,
		}, reservationID)
		if err != nil {
			t.Fatalf("create resource %d: %v", i, err)
		}
	}

	workerStore := provisioning.NewPostgresStore(workerPool)
	workerID := "compute-placement-test-" + suffix
	jobs, err := workerStore.Claim(ctx, workerID, 2, time.Minute)
	if err != nil {
		t.Fatalf("claim provisioning jobs: %v", err)
	}
	if len(jobs) != 2 {
		t.Fatalf("claimed %d jobs, want 2", len(jobs))
	}

	placements := make([]*contract.Placement, len(jobs))
	placementErrors := make([]error, len(jobs))
	var wg sync.WaitGroup
	for i := range jobs {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			placements[index], placementErrors[index] = workerStore.ResolvePlacement(ctx, jobs[index], workerID)
		}(i)
	}
	wg.Wait()

	placedIndex := -1
	noCapacityCount := 0
	for i := range jobs {
		if placements[i] != nil {
			if placedIndex != -1 {
				t.Fatal("more than one 5-vCPU job was placed on an 8-vCPU host")
			}
			placedIndex = i
		} else if errors.Is(placementErrors[i], provisioning.ErrNoCapacity) {
			noCapacityCount++
		} else {
			t.Fatalf("unexpected placement result for job %s: placement=%+v err=%v", jobs[i].ID, placements[i], placementErrors[i])
		}
	}
	if placedIndex == -1 || noCapacityCount != 1 {
		t.Fatalf("expected exactly one placement and one capacity rejection; placements=%+v errors=%+v", placements, placementErrors)
	}
	if placements[placedIndex].HostID != registration.Host.ID {
		t.Fatalf("placed on host %s, want %s", placements[placedIndex].HostID, registration.Host.ID)
	}

	// A retry for the same resource must return its original host reservation.
	retryPlacement, err := workerStore.ResolvePlacement(ctx, jobs[placedIndex], workerID)
	if err != nil || retryPlacement == nil || retryPlacement.HostID != registration.Host.ID {
		t.Fatalf("sticky placement retry changed host: placement=%+v err=%v", retryPlacement, err)
	}
	var activeReservations int
	if err := cleanupPool.QueryRow(ctx, `SELECT count(*) FROM compute.host_capacity_reservations WHERE host_id=$1::uuid AND status='active'`, registration.Host.ID).Scan(&activeReservations); err != nil {
		t.Fatalf("read host capacity reservations: %v", err)
	}
	if activeReservations != 1 {
		t.Fatalf("active host reservations=%d, want 1", activeReservations)
	}
}
