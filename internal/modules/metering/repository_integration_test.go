package metering

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
)

func TestUsageMeteringIngestionAggregationAndReconciliationIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	apiURL := os.Getenv("MYCLOUD_TEST_DATABASE_URL")
	if apiURL == "" {
		t.Skip("set MYCLOUD_TEST_DATABASE_URL to run PostgreSQL metering integration tests")
	}
	cleanupURL := os.Getenv("MYCLOUD_TEST_CLEANUP_DATABASE_URL")
	if cleanupURL == "" {
		t.Fatal("MYCLOUD_TEST_CLEANUP_DATABASE_URL is required")
	}

	apiPool := openMeteringPool(t, ctx, apiURL)
	cleanupPool := openMeteringPool(t, ctx, cleanupURL)

	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	suffix := hex.EncodeToString(random)
	var userID string
	if err := apiPool.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'Metering Integration Owner')
RETURNING id::text
`, "https://metering-test.invalid", "metering-owner-"+suffix, "metering-owner-"+suffix+"@example.test").Scan(&userID); err != nil {
		t.Fatalf("create metering integration identity: %v", err)
	}

	tenancyRepository := tenancy.NewRepository(apiPool)
	organization, err := tenancyRepository.CreateOrganization(ctx, userID, "Metering Test "+suffix, "metering-test-"+suffix)
	if err != nil {
		t.Fatalf("create metering integration organization: %v", err)
	}
	project, err := tenancyRepository.CreateProject(ctx, userID, organization.ID, "Metering Project", "metering-project-"+suffix)
	if err != nil {
		t.Fatalf("create metering integration project: %v", err)
	}
	otherProject, err := tenancyRepository.CreateProject(ctx, userID, organization.ID, "Other Metering Project", "metering-other-"+suffix)
	if err != nil {
		t.Fatalf("create second metering project: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
			`DELETE FROM iam.role_bindings WHERE organization_id = $1::uuid`, organization.ID,
		); cleanupErr != nil {
			t.Errorf("delete metering role bindings: %v", cleanupErr)
		}
		if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
			`DELETE FROM tenancy.projects WHERE organization_id = $1::uuid`, organization.ID,
		); cleanupErr != nil {
			t.Errorf("delete metering projects: %v", cleanupErr)
		}
		if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
			`DELETE FROM tenancy.organizations WHERE id = $1::uuid`, organization.ID,
		); cleanupErr != nil {
			t.Errorf("delete metering organization: %v", cleanupErr)
		}
		if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
			`DELETE FROM identity.users WHERE id = $1::uuid`, userID,
		); cleanupErr != nil {
			t.Errorf("delete metering identity: %v", cleanupErr)
		}
	})

	repository := NewRepository(apiPool)
	now := time.Now().UTC().Truncate(time.Minute)
	counterEnd := now.Add(-time.Minute)
	counterStart := counterEnd.Add(-10 * time.Minute)
	input := EventInput{
		MetricKey:     "network.egress_bytes",
		SourceID:      "host-agent-" + suffix,
		SourceEventID: "network-event-" + suffix,
		Quantity:      "1024.250000",
		PeriodStart:   counterStart,
		PeriodEnd:     counterEnd,
		Metadata:      []byte(`{"interface":"eth0","region":"local"}`),
	}
	first, err := repository.Ingest(ctx, userID, organization.ID, project.ID, input)
	if err != nil {
		t.Fatalf("ingest first counter event: %v", err)
	}
	if first.ID == "" || first.Unit != "byte" || first.MeasurementType != MeasurementCounter || first.Duplicate {
		t.Fatalf("unexpected first usage event: %+v", first)
	}

	duplicate, err := repository.Ingest(ctx, userID, organization.ID, project.ID, input)
	if err != nil {
		t.Fatalf("replay identical source event: %v", err)
	}
	if !duplicate.Duplicate || duplicate.ID != first.ID {
		t.Fatalf("idempotent replay = %+v; want same event marked duplicate", duplicate)
	}

	concurrentEnd := now.Add(-3 * time.Hour).Add(-time.Minute)
	concurrentInput := EventInput{
		MetricKey:     "network.egress_bytes",
		SourceID:      "host-agent-concurrent-" + suffix,
		SourceEventID: "concurrent-event-" + suffix,
		Quantity:      "7.250000",
		PeriodStart:   concurrentEnd.Add(-10 * time.Minute),
		PeriodEnd:     concurrentEnd,
	}
	const concurrentReplays = 5
	startConcurrent := make(chan struct{})
	concurrentResults := make([]UsageEvent, concurrentReplays)
	concurrentErrors := make([]error, concurrentReplays)
	var concurrentWG sync.WaitGroup
	for i := 0; i < concurrentReplays; i++ {
		concurrentWG.Add(1)
		go func(index int) {
			defer concurrentWG.Done()
			<-startConcurrent
			concurrentResults[index], concurrentErrors[index] = repository.Ingest(
				ctx, userID, organization.ID, project.ID, concurrentInput,
			)
		}(i)
	}
	close(startConcurrent)
	concurrentWG.Wait()
	createdCount := 0
	concurrentEventID := ""
	for i, result := range concurrentResults {
		if concurrentErrors[i] != nil {
			t.Fatalf("concurrent idempotent replay %d failed: %v", i, concurrentErrors[i])
		}
		if !result.Duplicate {
			createdCount++
		}
		if concurrentEventID == "" {
			concurrentEventID = result.ID
		} else if result.ID != concurrentEventID {
			t.Fatalf("concurrent replay returned multiple event IDs: %q and %q", concurrentEventID, result.ID)
		}
	}
	if createdCount != 1 || concurrentEventID == "" {
		t.Fatalf("concurrent idempotency created %d events with ID %q; want one", createdCount, concurrentEventID)
	}
	concurrentBucket := concurrentEnd.Truncate(time.Hour)
	concurrentHourly, err := repository.Hourly(ctx, userID, organization.ID, project.ID,
		"network.egress_bytes", concurrentBucket, concurrentBucket.Add(time.Hour))
	if err != nil {
		t.Fatalf("query concurrent replay hourly bucket: %v", err)
	}
	if len(concurrentHourly.Buckets) != 1 || concurrentHourly.Buckets[0].EventCount != 1 ||
		concurrentHourly.Buckets[0].QuantityTotal != "7.250000" {
		t.Fatalf("concurrent replay projected more than once: %+v", concurrentHourly.Buckets)
	}

	conflicting := input
	conflicting.Quantity = "1025"
	if _, err := repository.Ingest(ctx, userID, organization.ID, project.ID, conflicting); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("reusing source event id with another payload error = %v; want ErrIdempotencyConflict", err)
	}
	if _, err := repository.Ingest(ctx, userID, organization.ID, otherProject.ID, input); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("reusing source event id in another project error = %v; want generic ErrIdempotencyConflict", err)
	}

	bucketStart := counterEnd.Truncate(time.Hour)
	hourly, err := repository.Hourly(ctx, userID, organization.ID, project.ID,
		"network.egress_bytes", bucketStart, bucketStart.Add(time.Hour))
	if err != nil {
		t.Fatalf("query hourly network egress: %v", err)
	}
	if len(hourly.Buckets) != 1 {
		t.Fatalf("hourly bucket count = %d; want 1", len(hourly.Buckets))
	}
	if hourly.Buckets[0].EventCount != 1 || hourly.Buckets[0].QuantityTotal != "1024.250000" {
		t.Fatalf("hourly bucket = %+v; want one 1024.250000 byte event", hourly.Buckets[0])
	}

	observedAt := now.Add(-30 * time.Second)
	gauge := EventInput{
		MetricKey:     "compute.vcpu",
		SourceID:      "compute-host-" + suffix,
		SourceEventID: "gauge-current-" + suffix,
		Quantity:      "2.500000",
		PeriodStart:   observedAt,
		PeriodEnd:     observedAt,
	}
	if _, err := repository.Ingest(ctx, userID, organization.ID, project.ID, gauge); err != nil {
		t.Fatalf("ingest current compute gauge: %v", err)
	}
	stale := gauge
	stale.SourceEventID = "gauge-stale-" + suffix
	stale.Quantity = "9"
	stale.PeriodStart = observedAt.Add(-time.Minute)
	stale.PeriodEnd = stale.PeriodStart
	if _, err := repository.Ingest(ctx, userID, organization.ID, project.ID, stale); err != nil {
		t.Fatalf("ingest out-of-order gauge event: %v", err)
	}

	reconciliation, err := repository.ReconcileProject(ctx, userID, organization.ID, project.ID)
	if err != nil {
		t.Fatalf("reconcile project usage: %v", err)
	}
	var computeVCPU *ReconciliationItem
	for i := range reconciliation {
		if reconciliation[i].ResourceKey == "compute.vcpu" {
			computeVCPU = &reconciliation[i]
			break
		}
	}
	if computeVCPU == nil {
		t.Fatal("compute.vcpu reconciliation item missing")
	}
	if computeVCPU.ObservedQuantity == nil || *computeVCPU.ObservedQuantity != "2.500000" || computeVCPU.Status != "drift" {
		t.Fatalf("current gauge regressed or reconciliation incorrect: %+v", *computeVCPU)
	}
	if computeVCPU.LatestObservedAt == nil || !computeVCPU.LatestObservedAt.Equal(observedAt.Truncate(time.Microsecond)) {
		t.Fatalf("reconciliation latest_observed_at = %v; want %s", computeVCPU.LatestObservedAt, observedAt.Truncate(time.Microsecond))
	}

	// A caller with project-scoped RLS context must not see another project's
	// aggregate rows. The second project is active and has no metering events.
	otherHourly, err := repository.Hourly(ctx, userID, organization.ID, otherProject.ID,
		"network.egress_bytes", bucketStart, bucketStart.Add(time.Hour))
	if err != nil {
		t.Fatalf("query other project metering: %v", err)
	}
	if len(otherHourly.Buckets) != 0 {
		t.Fatalf("other project unexpectedly received %d metering buckets", len(otherHourly.Buckets))
	}

	if _, err := apiPool.Exec(ctx,
		`UPDATE metering.usage_events SET quantity = 0 WHERE id = $1::uuid`, first.ID,
	); err == nil {
		t.Fatal("mycloud_app unexpectedly updated an immutable usage event")
	}
	if _, err := apiPool.Exec(ctx,
		`DELETE FROM metering.usage_events WHERE id = $1::uuid`, first.ID,
	); err == nil {
		t.Fatal("mycloud_app unexpectedly deleted an immutable usage event")
	}
	if _, err := apiPool.Exec(ctx, `INSERT INTO metering.usage_hourly (
		organization_id, project_id, metric_key, bucket_start, event_count,
		quantity_total, min_quantity, max_quantity, first_event_at, last_event_at
	) VALUES ($1::uuid, $2::uuid, 'network.egress_bytes', $3, 1, 1, 1, 1, $3, $3)`,
		organization.ID, project.ID, bucketStart,
	); err == nil {
		t.Fatal("mycloud_app unexpectedly inserted a derived hourly projection")
	}
}

func openMeteringPool(t *testing.T, ctx context.Context, databaseURL string) *pgxpool.Pool {
	t.Helper()
	poolConfig, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatalf("parse metering integration database URL: %v", err)
	}
	poolConfig.MaxConns = 5
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		t.Fatalf("open metering integration database pool: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("ping metering integration database: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}
