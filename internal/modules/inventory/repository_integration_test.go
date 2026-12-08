package inventory

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestInventoryLifecycleRLSAndAuditIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	apiURL := os.Getenv("MYCLOUD_TEST_DATABASE_URL")
	if apiURL == "" {
		t.Skip("set MYCLOUD_TEST_DATABASE_URL to run PostgreSQL inventory integration tests")
	}
	cleanupURL := os.Getenv("MYCLOUD_TEST_CLEANUP_DATABASE_URL")
	if cleanupURL == "" {
		t.Fatal("MYCLOUD_TEST_CLEANUP_DATABASE_URL is required")
	}
	open := func(url string) *pgxpool.Pool {
		pool, err := pgxpool.New(ctx, url)
		if err != nil {
			t.Fatalf("open postgres pool: %v", err)
		}
		t.Cleanup(pool.Close)
		if err := pool.Ping(ctx); err != nil {
			t.Fatalf("ping postgres: %v", err)
		}
		return pool
	}
	apiPool, cleanupPool := open(apiURL), open(cleanupURL)
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	suffix := hex.EncodeToString(random)
	var userID string
	if err := apiPool.QueryRow(ctx, `INSERT INTO identity.users(issuer,subject,email,email_verified,display_name) VALUES($1,$2,$3,TRUE,'Inventory Integration Owner') RETURNING id::text`, "https://inventory-test.invalid", "inventory-owner-"+suffix, "inventory-owner-"+suffix+"@example.test").Scan(&userID); err != nil {
		t.Fatalf("create test identity: %v", err)
	}
	tenancyRepo := tenancy.NewRepository(apiPool)
	org, err := tenancyRepo.CreateOrganization(ctx, userID, "Inventory Test "+suffix, "inventory-test-"+suffix)
	if err != nil {
		t.Fatalf("create organization: %v", err)
	}
	project, err := tenancyRepo.CreateProject(ctx, userID, org.ID, "Inventory Project", "inventory-project-"+suffix)
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	other, err := tenancyRepo.CreateProject(ctx, userID, org.ID, "Other Inventory Project", "inventory-other-"+suffix)
	if err != nil {
		t.Fatalf("create other project: %v", err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer ccancel()
		_, _ = cleanupPool.Exec(cctx, `DELETE FROM iam.role_bindings WHERE organization_id=$1::uuid`, org.ID)
		_, _ = cleanupPool.Exec(cctx, `DELETE FROM tenancy.projects WHERE organization_id=$1::uuid`, org.ID)
		_, _ = cleanupPool.Exec(cctx, `DELETE FROM tenancy.organizations WHERE id=$1::uuid`, org.ID)
		_, _ = cleanupPool.Exec(cctx, `DELETE FROM identity.users WHERE id=$1::uuid`, userID)
	})
	var reservationID string
	if err := cleanupPool.QueryRow(ctx, `INSERT INTO quotas.reservation_groups(organization_id,project_id,created_by_user_id,idempotency_key,request_payload,status,expires_at) VALUES($1::uuid,$2::uuid,$3::uuid,$4,'[{"resource_key":"compute.instances","quantity":1}]'::jsonb,'reserved',statement_timestamp()+interval '15 minutes') RETURNING id::text`, org.ID, project.ID, userID, "inventory-reserve-"+suffix).Scan(&reservationID); err != nil {
		t.Fatalf("create fixture quota reservation: %v", err)
	}
	repo := NewRepository(apiPool)
	input := CreateInput{ResourceType: "compute.instance", ResourceKey: "compute.instances", Name: "integration-vm", Provider: "libvirt", Region: "local-1", Quantity: 1, IdempotencyKey: "inventory-create-" + suffix, Metadata: []byte(`{"test":true}`)}
	resource, err := repo.Create(ctx, userID, org.ID, project.ID, input, reservationID)
	if err != nil {
		t.Fatalf("register inventory resource: %v", err)
	}
	if resource.Status != StatusPending {
		t.Fatalf("initial status=%q, want pending", resource.Status)
	}
	duplicate, err := repo.Create(ctx, userID, org.ID, project.ID, input, reservationID)
	if err != nil {
		t.Fatalf("idempotent resource registration: %v", err)
	}
	if duplicate.ID != resource.ID {
		t.Fatalf("duplicate returned %s, want %s", duplicate.ID, resource.ID)
	}
	var queuedJobs int
	if err := cleanupPool.QueryRow(ctx, `SELECT count(*) FROM inventory.provisioning_jobs WHERE organization_id=$1::uuid AND project_id=$2::uuid AND resource_id=$3::uuid AND operation='provision' AND status='queued'`, org.ID, project.ID, resource.ID).Scan(&queuedJobs); err != nil {
		t.Fatalf("read provisioning queue entry: %v", err)
	}
	if queuedJobs != 1 {
		t.Fatalf("provisioning jobs=%d, want exactly one idempotent queue entry", queuedJobs)
	}

	operationPage, err := repo.ListOperations(ctx, userID, org.ID, project.ID, OperationFilters{})
	if err != nil {
		t.Fatalf("list project operations: %v", err)
	}
	if len(operationPage.Items) != 1 || operationPage.Items[0].Status != "queued" || operationPage.Items[0].ResourceID != resource.ID {
		t.Fatalf("unexpected operation list: %+v", operationPage)
	}
	operation := operationPage.Items[0]
	attempts, err := repo.ListOperationAttempts(ctx, userID, org.ID, project.ID, operation.ID)
	if err != nil {
		t.Fatalf("list operation attempts: %v", err)
	}
	if len(attempts) == 0 || attempts[len(attempts)-1].EventType != "queued" {
		t.Fatalf("expected initial queued event, got %+v", attempts)
	}
	if _, err := repo.GetOperation(ctx, userID, org.ID, other.ID, operation.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-project operation read error=%v, want not found", err)
	}
	if _, err := apiPool.Exec(ctx, `DELETE FROM inventory.provisioning_job_events WHERE provisioning_job_id=$1::uuid`, operation.ID); err == nil {
		t.Fatal("mycloud_app unexpectedly deleted immutable operation history")
	}
	if _, err := repo.Get(ctx, userID, org.ID, other.ID, resource.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-project read error=%v, want not found", err)
	}
	// Concurrent retries of the same transition must serialize on the resource
	// row and emit exactly one lifecycle event for the state change.
	const transitionRetries = 4
	start := make(chan struct{})
	transitionErrors := make([]error, transitionRetries)
	var wg sync.WaitGroup
	for i := 0; i < transitionRetries; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			_, transitionErrors[index] = repo.Transition(ctx, userID, org.ID, project.ID, resource.ID, TransitionInput{ToStatus: StatusProvisioning})
		}(i)
	}
	close(start)
	wg.Wait()
	for i, transitionErr := range transitionErrors {
		if transitionErr != nil {
			t.Fatalf("concurrent provisioning retry %d: %v", i, transitionErr)
		}
	}
	active, err := repo.Transition(ctx, userID, org.ID, project.ID, resource.ID, TransitionInput{ToStatus: StatusActive, ExternalResourceID: "provider-vm-" + suffix})
	if err != nil {
		t.Fatalf("transition to active: %v", err)
	}
	if active.Status != StatusActive {
		t.Fatalf("status=%s, want active", active.Status)
	}
	events, err := repo.ListEvents(ctx, userID, org.ID, project.ID, resource.ID)
	if err != nil {
		t.Fatalf("list lifecycle events: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("lifecycle event count=%d, want 3", len(events))
	}
	if _, err := apiPool.Exec(ctx, `UPDATE inventory.resources SET status='deleted' WHERE id=$1::uuid`, resource.ID); err == nil {
		t.Fatal("mycloud_app unexpectedly updated inventory state directly")
	}
	if _, err := apiPool.Exec(ctx, `DELETE FROM inventory.lifecycle_events WHERE resource_id=$1::uuid`, resource.ID); err == nil {
		t.Fatal("mycloud_app unexpectedly deleted lifecycle audit events")
	}

	// Verify the full manual cleanup retry path against the database trigger:
	// a dead-lettered delete becomes eligible, is requeued through the normal
	// resource transition, and emits a retry_requested history event.
	if _, err := repo.Transition(ctx, userID, org.ID, project.ID, resource.ID, TransitionInput{ToStatus: StatusDeleting}); err != nil {
		t.Fatalf("queue resource cleanup: %v", err)
	}
	var deleteJobID string
	if err := cleanupPool.QueryRow(ctx, `SELECT id::text FROM inventory.provisioning_jobs WHERE resource_id=$1::uuid AND operation='delete'`, resource.ID).Scan(&deleteJobID); err != nil {
		t.Fatalf("load cleanup job: %v", err)
	}
	if _, err := cleanupPool.Exec(ctx, `UPDATE inventory.provisioning_jobs SET status='running',attempt_count=1,locked_at=statement_timestamp(),locked_by='inventory-integration-worker',updated_at=statement_timestamp() WHERE id=$1::uuid`, deleteJobID); err != nil {
		t.Fatalf("simulate cleanup attempt: %v", err)
	}
	if _, err := repo.Transition(ctx, userID, org.ID, project.ID, resource.ID, TransitionInput{ToStatus: StatusFailed, FailureReason: "simulated_cleanup_failure"}); err != nil {
		t.Fatalf("mark cleanup resource failed: %v", err)
	}
	if _, err := cleanupPool.Exec(ctx, `UPDATE inventory.provisioning_jobs SET status='dead_letter',locked_at=NULL,locked_by=NULL,last_error='simulated_cleanup_failure',completed_at=statement_timestamp(),updated_at=statement_timestamp() WHERE id=$1::uuid`, deleteJobID); err != nil {
		t.Fatalf("dead-letter cleanup job: %v", err)
	}
	service := NewService(repo, &fakeQuota{})
	retried, err := service.RetryOperation(ctx, userID, org.ID, project.ID, deleteJobID)
	if err != nil {
		t.Fatalf("retry failed cleanup operation: %v", err)
	}
	if retried.Status != "queued" || retried.ResourceStatus != StatusDeleting || retried.AttemptCount != 0 || retried.CanRetry {
		t.Fatalf("cleanup retry did not reset the job safely: %+v", retried)
	}
	retryEvents, err := repo.ListOperationAttempts(ctx, userID, org.ID, project.ID, deleteJobID)
	if err != nil {
		t.Fatalf("list retried cleanup history: %v", err)
	}
	var sawDeadLetter, sawRetry bool
	for _, event := range retryEvents {
		sawDeadLetter = sawDeadLetter || event.EventType == "dead_lettered"
		sawRetry = sawRetry || event.EventType == "retry_requested"
	}
	if !sawDeadLetter || !sawRetry {
		t.Fatalf("expected dead_lettered and retry_requested history events, got %+v", retryEvents)
	}
}
