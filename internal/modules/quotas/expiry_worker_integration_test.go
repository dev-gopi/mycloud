package quotas

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
)

func TestQuotaExpiryWorkerIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	apiURL := os.Getenv("MYCLOUD_TEST_DATABASE_URL")
	if apiURL == "" {
		t.Skip("set MYCLOUD_TEST_DATABASE_URL to run PostgreSQL quota expiry worker integration tests")
	}
	workerURL := os.Getenv("MYCLOUD_TEST_QUOTA_WORKER_DATABASE_URL")
	if workerURL == "" {
		t.Fatal("MYCLOUD_TEST_QUOTA_WORKER_DATABASE_URL is required for quota expiry worker integration tests")
	}
	cleanupURL := os.Getenv("MYCLOUD_TEST_CLEANUP_DATABASE_URL")
	if cleanupURL == "" {
		t.Fatal("MYCLOUD_TEST_CLEANUP_DATABASE_URL is required")
	}

	apiPool := openQuotaPool(t, ctx, apiURL, "mycloud_app", "mycloud_app")
	workerPool := openQuotaPool(t, ctx, workerURL, "mycloud_quota_worker", "mycloud_quota_worker")
	cleanupPool := openQuotaPool(t, ctx, cleanupURL, "mycloud_migrator", "mycloud_owner")

	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	suffix := hex.EncodeToString(random)
	var userID string
	if err := apiPool.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'Quota Expiry Worker Integration Owner')
RETURNING id::text
`, "https://quota-expiry-worker-test.invalid", "quota-expiry-owner-"+suffix, "quota-expiry-owner-"+suffix+"@example.test").Scan(&userID); err != nil {
		t.Fatalf("create quota expiry worker identity: %v", err)
	}

	tenancyRepository := tenancy.NewRepository(apiPool)
	organization, err := tenancyRepository.CreateOrganization(ctx, userID, "Quota Expiry Test "+suffix, "quota-expiry-test-"+suffix)
	if err != nil {
		t.Fatalf("create quota expiry worker organization: %v", err)
	}
	project, err := tenancyRepository.CreateProject(ctx, userID, organization.ID, "Quota Expiry Project", "quota-expiry-project-"+suffix)
	if err != nil {
		t.Fatalf("create quota expiry worker project: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
			`DELETE FROM iam.role_bindings WHERE organization_id = $1::uuid`, organization.ID,
		); cleanupErr != nil {
			t.Errorf("delete quota expiry worker role bindings: %v", cleanupErr)
		}
		if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
			`DELETE FROM tenancy.projects WHERE organization_id = $1::uuid`, organization.ID,
		); cleanupErr != nil {
			t.Errorf("delete quota expiry worker projects: %v", cleanupErr)
		}
		if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
			`DELETE FROM tenancy.organizations WHERE id = $1::uuid`, organization.ID,
		); cleanupErr != nil {
			t.Errorf("delete quota expiry worker organization: %v", cleanupErr)
		}
		if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
			`DELETE FROM identity.users WHERE id = $1::uuid`, userID,
		); cleanupErr != nil {
			t.Errorf("delete quota expiry worker identity: %v", cleanupErr)
		}
	})

	apiRepository := NewRepository(apiPool)
	if _, err := apiRepository.SetLimit(ctx, userID, organization.ID, "", "compute.vcpu", 4); err != nil {
		t.Fatalf("set organization vCPU limit: %v", err)
	}
	first, err := apiRepository.ReserveResources(ctx, userID, organization.ID, project.ID,
		"expiry-worker-first-"+suffix,
		[]ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 1}}, 5*time.Minute)
	if err != nil {
		t.Fatalf("create first expiry worker reservation: %v", err)
	}
	second, err := apiRepository.ReserveResources(ctx, userID, organization.ID, project.ID,
		"expiry-worker-second-"+suffix,
		[]ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 1}}, 5*time.Minute)
	if err != nil {
		t.Fatalf("create second expiry worker reservation: %v", err)
	}
	if _, err := cleanupPool.Exec(ctx, `
UPDATE quotas.reservation_groups
SET expires_at = statement_timestamp() - interval '1 second'
WHERE id::text = ANY($1::text[])
`, []string{first.ID, second.ID}); err != nil {
		t.Fatalf("mark quota reservations expired: %v", err)
	}

	workerRepository := NewRepository(workerPool)
	type sweepResult struct {
		batch   int
		expired int
		err     error
	}
	startSweeps := make(chan struct{})
	results := make(chan sweepResult, 2)
	var workers sync.WaitGroup
	for i := 0; i < 2; i++ {
		workers.Add(1)
		go func(batch int) {
			defer workers.Done()
			<-startSweeps
			expired, expireErr := workerRepository.ExpireDueReservations(ctx, 1)
			results <- sweepResult{batch: batch, expired: expired, err: expireErr}
		}(i + 1)
	}
	close(startSweeps)
	workers.Wait()
	close(results)
	for result := range results {
		if result.err != nil {
			t.Fatalf("concurrent worker expiry batch %d: %v", result.batch, result.err)
		}
		if result.expired != 1 {
			t.Fatalf("concurrent worker expiry batch %d expired %d reservations, want 1", result.batch, result.expired)
		}
	}
	if expired, err := workerRepository.ExpireDueReservations(ctx, 1); err != nil || expired != 0 {
		t.Fatalf("empty worker expiry batch = %d, error=%v; want 0, nil", expired, err)
	}

	for _, reservationID := range []string{first.ID, second.ID} {
		var status string
		if err := cleanupPool.QueryRow(ctx,
			`SELECT status FROM quotas.reservation_groups WHERE id = $1::uuid`, reservationID,
		).Scan(&status); err != nil {
			t.Fatalf("read expired reservation %s: %v", reservationID, err)
		}
		if status != "expired" {
			t.Fatalf("reservation %s status = %q, want expired", reservationID, status)
		}
	}
	var organizationReserved, projectReserved int64
	if err := cleanupPool.QueryRow(ctx, `
SELECT
    COALESCE(max(reserved) FILTER (WHERE scope_type = 'organization'), 0),
    COALESCE(max(reserved) FILTER (WHERE scope_type = 'project'), 0)
FROM quotas.usage
WHERE organization_id = $1::uuid AND resource_key = 'compute.vcpu'
`, organization.ID).Scan(&organizationReserved, &projectReserved); err != nil {
		t.Fatalf("read organization/project reserved counters after worker expiry: %v", err)
	}
	if organizationReserved != 0 || projectReserved != 0 {
		t.Fatalf("reserved counters after worker expiry: organization=%d project=%d; want both 0",
			organizationReserved, projectReserved)
	}

	// The worker can invoke only the reviewed global wrapper; it has no direct
	// read/write access to tenant quota tables or the per-tenant expiry helper.
	var hasQuotaSchemaUsage, hasAnyQuotaTablePrivilege bool
	var canExecuteWorkerExpiry, canExecuteTenantExpiry bool
	if err := workerPool.QueryRow(ctx, `
SELECT
    has_schema_privilege(current_user, 'quotas', 'USAGE'),
    EXISTS (
        SELECT 1
        FROM unnest(ARRAY[
            'quotas.resource_catalog'::regclass,
            'quotas.limits'::regclass,
            'quotas.usage'::regclass,
            'quotas.reservation_groups'::regclass,
            'quotas.reservation_items'::regclass
        ]) AS t(table_oid)
        CROSS JOIN unnest(ARRAY[
            'SELECT', 'INSERT', 'UPDATE', 'DELETE', 'TRUNCATE', 'REFERENCES', 'TRIGGER'
        ]) AS p(privilege_name)
        WHERE has_table_privilege(current_user, t.table_oid, p.privilege_name)
    ),
    has_function_privilege(current_user, 'quotas.expire_due_reservations_worker(integer)', 'EXECUTE'),
    has_function_privilege(current_user, 'quotas.expire_due_reservations(uuid,integer)', 'EXECUTE')
`).Scan(&hasQuotaSchemaUsage, &hasAnyQuotaTablePrivilege, &canExecuteWorkerExpiry, &canExecuteTenantExpiry); err != nil {
		t.Fatalf("inspect quota worker privileges: %v", err)
	}
	if !hasQuotaSchemaUsage || hasAnyQuotaTablePrivilege || !canExecuteWorkerExpiry || canExecuteTenantExpiry {
		t.Fatalf("unexpected worker privileges: schema_usage=%v any_table_privilege=%v execute_global=%v execute_tenant_helper=%v",
			hasQuotaSchemaUsage, hasAnyQuotaTablePrivilege, canExecuteWorkerExpiry, canExecuteTenantExpiry)
	}

	var isSecurityDefiner bool
	var functionOwner string
	var hasFixedSearchPath bool
	if err := cleanupPool.QueryRow(ctx, `
SELECT p.prosecdef,
       pg_get_userbyid(p.proowner),
       COALESCE(array_position(p.proconfig, 'search_path=pg_catalog'), 0) > 0
FROM pg_proc p
JOIN pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname = 'quotas'
  AND p.proname = 'expire_due_reservations_worker'
  AND pg_get_function_identity_arguments(p.oid) = 'p_batch_size integer'
`).Scan(&isSecurityDefiner, &functionOwner, &hasFixedSearchPath); err != nil {
		t.Fatalf("inspect global expiry function security attributes: %v", err)
	}
	if !isSecurityDefiner || functionOwner != "mycloud_owner" || !hasFixedSearchPath {
		t.Fatalf("unsafe global expiry function attributes: security_definer=%v owner=%q fixed_search_path=%v",
			isSecurityDefiner, functionOwner, hasFixedSearchPath)
	}

	_, err = workerPool.Exec(ctx, `SELECT count(*) FROM quotas.reservation_groups`)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("worker direct quota-table read error = %v, want SQLSTATE 42501", err)
	}
	_, err = workerPool.Exec(ctx, `UPDATE quotas.usage SET reserved = reserved WHERE FALSE`)
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("worker direct quota-table update error = %v, want SQLSTATE 42501", err)
	}
	_, err = workerPool.Exec(ctx, `SELECT quotas.expire_due_reservations($1::uuid, 1)`, organization.ID)
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("worker tenant-helper execute error = %v, want SQLSTATE 42501", err)
	}
	_, err = workerPool.Exec(ctx, `SELECT quotas.expire_due_reservations_worker(0)`)
	if !errors.As(err, &pgErr) || pgErr.Code != "22023" {
		t.Fatalf("worker invalid batch-size error = %v, want SQLSTATE 22023", err)
	}

	var apiCanExecuteWorkerExpiry, outboxCanExecuteWorkerExpiry bool
	if err := cleanupPool.QueryRow(ctx, `
SELECT
    has_function_privilege('mycloud_app', 'quotas.expire_due_reservations_worker(integer)', 'EXECUTE'),
    has_function_privilege('mycloud_worker', 'quotas.expire_due_reservations_worker(integer)', 'EXECUTE')
`).Scan(&apiCanExecuteWorkerExpiry, &outboxCanExecuteWorkerExpiry); err != nil {
		t.Fatalf("inspect API/outbox worker-function privileges: %v", err)
	}
	if apiCanExecuteWorkerExpiry || outboxCanExecuteWorkerExpiry {
		t.Fatalf("API and outbox roles must not execute the quota expiry function: api=%v outbox=%v",
			apiCanExecuteWorkerExpiry, outboxCanExecuteWorkerExpiry)
	}
	_, err = apiPool.Exec(ctx, `SELECT quotas.expire_due_reservations_worker(1)`)
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("API role worker-function execute error = %v, want SQLSTATE 42501", err)
	}
}
