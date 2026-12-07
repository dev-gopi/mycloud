package audit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestOrganizationAuditHistoryPaginationAndFiltersIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	apiURL := os.Getenv("MYCLOUD_TEST_DATABASE_URL")
	if apiURL == "" {
		t.Skip("set MYCLOUD_TEST_DATABASE_URL to run PostgreSQL audit integration tests")
	}
	cleanupURL := os.Getenv("MYCLOUD_TEST_CLEANUP_DATABASE_URL")
	if cleanupURL == "" {
		t.Fatal("MYCLOUD_TEST_CLEANUP_DATABASE_URL is required")
	}
	open := func(url string) *pgxpool.Pool {
		t.Helper()
		pool, err := pgxpool.New(ctx, url)
		if err != nil {
			t.Fatalf("open PostgreSQL pool: %v", err)
		}
		t.Cleanup(pool.Close)
		if err := pool.Ping(ctx); err != nil {
			t.Fatalf("ping PostgreSQL: %v", err)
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
	if err := cleanupPool.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'Audit Integration Root')
RETURNING id::text
`, "https://audit-test.invalid", "audit-root-"+suffix, "audit-root-"+suffix+"@example.test").Scan(&userID); err != nil {
		t.Fatalf("create integration user: %v", err)
	}

	tenancyRepo := tenancy.NewRepository(apiPool)
	org, err := tenancyRepo.CreateOrganization(ctx, userID, "Audit Test "+suffix, "audit-test-"+suffix)
	if err != nil {
		t.Fatalf("create organization: %v", err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer ccancel()
		_, _ = cleanupPool.Exec(cctx, `DELETE FROM audit.events WHERE organization_id = $1::uuid`, org.ID)
		_, _ = cleanupPool.Exec(cctx, `DELETE FROM tenancy.organizations WHERE id = $1::uuid`, org.ID)
		_, _ = cleanupPool.Exec(cctx, `DELETE FROM identity.users WHERE id = $1::uuid`, userID)
	})

	older := time.Now().UTC().Add(-2 * time.Minute)
	newer := time.Now().UTC().Add(-time.Minute)
	for _, fixture := range []struct {
		time   time.Time
		action string
		meta   string
	}{
		{older, "organization.invitation.created", `{"email":"one@example.test"}`},
		{newer, "organization.member.role_changed", `{"new_role":"billing_admin"}`},
	} {
		if _, err := cleanupPool.Exec(ctx, `
INSERT INTO audit.events (organization_id, actor_user_id, target_user_id, action, metadata, occurred_at)
VALUES ($1::uuid, $2::uuid, $2::uuid, $3, $4::jsonb, $5)
`, org.ID, userID, fixture.action, fixture.meta, fixture.time); err != nil {
			t.Fatalf("insert audit fixture %s: %v", fixture.action, err)
		}
	}

	repo := NewRepository(apiPool)
	first, err := repo.ListOrganizationEvents(ctx, userID, org.ID, Filters{PageSize: 1})
	if err != nil {
		t.Fatalf("list first audit page: %v", err)
	}
	if len(first.Items) != 1 || first.Items[0].Action != "organization.created" || first.NextPageToken == "" {
		t.Fatalf("unexpected first audit page: %+v", first)
	}
	second, err := repo.ListOrganizationEvents(ctx, userID, org.ID, Filters{PageSize: 1, PageToken: first.NextPageToken})
	if err != nil {
		t.Fatalf("list second audit page: %v", err)
	}
	if len(second.Items) != 1 || second.Items[0].Action != "organization.member.role_changed" {
		t.Fatalf("unexpected second audit page: %+v", second)
	}

	filtered, err := repo.ListOrganizationEvents(ctx, userID, org.ID, Filters{
		Action: "organization.invitation.created", TargetUserID: userID, PageSize: 10,
	})
	if err != nil {
		t.Fatalf("list filtered audit events: %v", err)
	}
	if len(filtered.Items) != 1 || filtered.Items[0].Action != "organization.invitation.created" {
		t.Fatalf("unexpected filtered audit result: %+v", filtered)
	}
}
