package quotas

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
	"github.com/dev-gopi/mycloud/internal/platform/dbscope"
)

func TestQuotaReservationAndTenantIsolationIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	apiURL := os.Getenv("MYCLOUD_TEST_DATABASE_URL")
	if apiURL == "" {
		t.Skip("set MYCLOUD_TEST_DATABASE_URL to run PostgreSQL quota integration tests")
	}
	cleanupURL := os.Getenv("MYCLOUD_TEST_CLEANUP_DATABASE_URL")
	if cleanupURL == "" {
		t.Fatal("MYCLOUD_TEST_CLEANUP_DATABASE_URL is required")
	}

	apiPool := openQuotaPool(t, ctx, apiURL, "mycloud_app", "mycloud_app")
	cleanupPool := openQuotaPool(t, ctx, cleanupURL, "mycloud_migrator", "mycloud_owner")

	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	suffix := hex.EncodeToString(random)
	issuer := "https://quota-test.invalid"
	var userID string
	if err := apiPool.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'Quota Integration Owner')
RETURNING id::text
`, issuer, "quota-owner-"+suffix, "quota-owner-"+suffix+"@example.test").Scan(&userID); err != nil {
		t.Fatalf("create quota integration identity: %v", err)
	}

	tenancyRepository := tenancy.NewRepository(apiPool)
	organization, err := tenancyRepository.CreateOrganization(ctx, userID, "Quota Test "+suffix, "quota-test-"+suffix)
	if err != nil {
		t.Fatalf("create quota integration organization: %v", err)
	}
	project, err := tenancyRepository.CreateProject(ctx, userID, organization.ID, "Quota Project", "quota-project-"+suffix)
	if err != nil {
		t.Fatalf("create quota integration project: %v", err)
	}
	otherProject, err := tenancyRepository.CreateProject(ctx, userID, organization.ID, "Quota Other Project", "quota-other-project-"+suffix)
	if err != nil {
		t.Fatalf("create second quota integration project: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
			`DELETE FROM tenancy.organizations WHERE id = $1::uuid`, organization.ID,
		); cleanupErr != nil {
			t.Errorf("delete quota test organization: %v", cleanupErr)
		}
		if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
			`DELETE FROM identity.users WHERE id = $1::uuid`, userID,
		); cleanupErr != nil {
			t.Errorf("delete quota test identity: %v", cleanupErr)
		}
	})

	repository := NewRepository(apiPool)
	unconfiguredViews, err := repository.List(ctx, userID, organization.ID, project.ID)
	if err != nil {
		t.Fatalf("list quotas before configuration: %v", err)
	}
	unconfiguredVCPU := findQuota(t, unconfiguredViews, "compute.vcpu")
	if unconfiguredVCPU.OrganizationLimit != nil || unconfiguredVCPU.ProjectLimit != nil ||
		unconfiguredVCPU.EffectiveLimit != nil || unconfiguredVCPU.Available != nil {
		t.Fatalf("unconfigured quota must not expose an implicit numeric limit: %+v", unconfiguredVCPU)
	}
	if _, err := repository.ReserveResources(ctx, userID, organization.ID, project.ID,
		"unconfigured-"+suffix,
		[]ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 1}}, 5*time.Minute,
	); !errors.Is(err, ErrQuotaNotConfigured) {
		t.Fatalf("reservation without configured organization quota error = %v, want ErrQuotaNotConfigured", err)
	}
	setLimit := func(key string, limit int64) {
		t.Helper()
		if _, err := repository.SetLimit(ctx, userID, organization.ID, "", key, limit); err != nil {
			t.Fatalf("set organization quota %s=%d: %v", key, limit, err)
		}
	}
	setLimit("compute.instances", 2)
	setLimit("compute.vcpu", 4)
	setLimit("compute.memory_mib", 4096)

	request := []ResourceRequest{
		{ResourceKey: "compute.memory_mib", Quantity: 2048},
		{ResourceKey: "compute.vcpu", Quantity: 2},
		{ResourceKey: "compute.instances", Quantity: 1},
	}
	first, err := repository.ReserveResources(ctx, userID, organization.ID, project.ID, "reserve-first-"+suffix, request, 5*time.Minute)
	if err != nil {
		t.Fatalf("reserve multi-resource request: %v", err)
	}
	if first.Status != "reserved" || len(first.Items) != 3 {
		t.Fatalf("unexpected reservation result: %+v", first)
	}

	same, err := repository.ReserveResources(ctx, userID, organization.ID, project.ID, first.IdempotencyKey, request, 5*time.Minute)
	if err != nil {
		t.Fatalf("repeat idempotent reservation: %v", err)
	}
	if same.ID != first.ID {
		t.Fatalf("idempotent replay returned %s, want %s", same.ID, first.ID)
	}
	if _, err := repository.ReserveResources(ctx, userID, organization.ID, otherProject.ID,
		first.IdempotencyKey, request, 5*time.Minute,
	); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("cross-project idempotency reuse error = %v, want ErrIdempotencyConflict", err)
	}
	_, err = repository.ReserveResources(ctx, userID, organization.ID, project.ID, first.IdempotencyKey,
		[]ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 1}}, 5*time.Minute)
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("idempotency payload mismatch error = %v, want ErrIdempotencyConflict", err)
	}

	views, err := repository.List(ctx, userID, organization.ID, project.ID)
	if err != nil {
		t.Fatalf("list project quotas after reserve: %v", err)
	}
	vcpu := findQuota(t, views, "compute.vcpu")
	if vcpu.Reserved == nil || *vcpu.Reserved != 2 || vcpu.Allocated == nil || *vcpu.Allocated != 0 {
		t.Fatalf("unexpected reserved vCPU usage: %+v", vcpu)
	}
	if _, err := repository.SetLimit(ctx, userID, organization.ID, "", "compute.vcpu", 1); !errors.Is(err, ErrLimitBelowUsage) {
		t.Fatalf("lower organization limit below reserved usage error = %v, want ErrLimitBelowUsage", err)
	}
	if _, err := repository.SetLimit(ctx, userID, organization.ID, project.ID, "compute.vcpu", 5); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("project limit above organization cap error = %v, want ErrInvalidInput", err)
	}
	if _, err := repository.SetLimit(ctx, userID, organization.ID, project.ID, "compute.vcpu", 3); err != nil {
		t.Fatalf("set project vCPU override: %v", err)
	}
	if _, err := repository.ReserveResources(ctx, userID, organization.ID, project.ID, "project-cap-"+suffix,
		[]ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 2}}, 5*time.Minute); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("project quota overflow error = %v, want ErrQuotaExceeded", err)
	}
	// Verify that quota-read and usage-read are independent permissions.
	// These users are active project members but receive only one permission.
	createTestIdentity := func(subject, displayName string) string {
		t.Helper()
		var id string
		email := subject + "-" + suffix + "@example.test"
		if err := apiPool.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, $4)
RETURNING id::text
`, issuer, subject+"-"+suffix, email, displayName).Scan(&id); err != nil {
			t.Fatalf("create %s identity: %v", displayName, err)
		}
		t.Cleanup(func() {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cleanupCancel()
			if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
				`DELETE FROM identity.users WHERE id = $1::uuid`, id,
			); cleanupErr != nil {
				t.Errorf("delete %s identity: %v", displayName, cleanupErr)
			}
		})
		return id
	}
	quotaReaderID := createTestIdentity("quota-reader", "Quota-only Reader")
	usageReaderID := createTestIdentity("usage-reader", "Usage-only Reader")
	for _, id := range []string{quotaReaderID, usageReaderID} {
		if _, err := cleanupPool.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (organization_id, user_id, status)
VALUES ($1::uuid, $2::uuid, 'active')
`, organization.ID, id); err != nil {
			t.Fatalf("create restricted quota reader organization membership: %v", err)
		}
		if _, err := cleanupPool.Exec(ctx, `
INSERT INTO tenancy.project_memberships (organization_id, project_id, user_id, status)
VALUES ($1::uuid, $2::uuid, $3::uuid, 'active')
`, organization.ID, project.ID, id); err != nil {
			t.Fatalf("create restricted quota reader project membership: %v", err)
		}
	}
	createProjectRole := func(roleKey, permission string, targetUserID string) {
		t.Helper()
		var roleID string
		if err := cleanupPool.QueryRow(ctx, `
INSERT INTO iam.roles (scope_type, role_key, display_name, is_system)
VALUES ('project', $1, $2, FALSE)
RETURNING id::text
`, roleKey+"-"+suffix, roleKey).Scan(&roleID); err != nil {
			t.Fatalf("create %s project role: %v", roleKey, err)
		}
		if _, err := cleanupPool.Exec(ctx, `
INSERT INTO iam.role_permissions (scope_type, role_id, permission_key)
VALUES ('project', $1::uuid, $2)
`, roleID, permission); err != nil {
			t.Fatalf("grant %s permission to role: %v", roleKey, err)
		}
		if _, err := cleanupPool.Exec(ctx, `
INSERT INTO iam.role_bindings (
    organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id
) VALUES ($1::uuid, $2::uuid, $3::uuid, 'project', $4::uuid, $5::uuid)
`, organization.ID, project.ID, targetUserID, roleID, userID); err != nil {
			t.Fatalf("bind %s project role: %v", roleKey, err)
		}
		t.Cleanup(func() {
			cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cleanupCancel()
			if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
				`DELETE FROM iam.role_bindings WHERE role_id = $1::uuid`, roleID,
			); cleanupErr != nil {
				t.Errorf("delete %s project role bindings: %v", roleKey, cleanupErr)
				return
			}
			if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
				`DELETE FROM iam.roles WHERE id = $1::uuid`, roleID,
			); cleanupErr != nil {
				t.Errorf("delete %s project role: %v", roleKey, cleanupErr)
			}
		})
	}
	createProjectRole("quota-read-only", "quotas.read", quotaReaderID)
	createProjectRole("usage-read-only", "usage.read", usageReaderID)

	// A user who loses a resource permission must not be able to retrieve an
	// old reservation by replaying its idempotency key or commit that
	// reservation. They may still release it to free reserved capacity.
	revokedPermissionUserID := createTestIdentity("revoked-compute-user", "Revoked Compute User")
	if _, err := cleanupPool.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (organization_id, user_id, status)
VALUES ($1::uuid, $2::uuid, 'active')
`, organization.ID, revokedPermissionUserID); err != nil {
		t.Fatalf("create revoked-permission organization membership: %v", err)
	}
	if _, err := cleanupPool.Exec(ctx, `
INSERT INTO tenancy.project_memberships (organization_id, project_id, user_id, status)
VALUES ($1::uuid, $2::uuid, $3::uuid, 'active')
`, organization.ID, project.ID, revokedPermissionUserID); err != nil {
		t.Fatalf("create revoked-permission project membership: %v", err)
	}
	var revokedRoleID string
	if err := cleanupPool.QueryRow(ctx, `
INSERT INTO iam.roles (scope_type, role_key, display_name, is_system)
VALUES ('project', $1, 'Temporary Compute Creator', FALSE)
RETURNING id::text
`, "revoked-compute-"+suffix).Scan(&revokedRoleID); err != nil {
		t.Fatalf("create temporary compute role: %v", err)
	}
	if _, err := cleanupPool.Exec(ctx, `
INSERT INTO iam.role_permissions (scope_type, role_id, permission_key)
VALUES ('project', $1::uuid, 'compute.instances.create')
`, revokedRoleID); err != nil {
		t.Fatalf("grant temporary compute permission: %v", err)
	}
	if _, err := cleanupPool.Exec(ctx, `
INSERT INTO iam.role_bindings (
    organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id
) VALUES ($1::uuid, $2::uuid, $3::uuid, 'project', $4::uuid, $5::uuid)
`, organization.ID, project.ID, revokedPermissionUserID, revokedRoleID, userID); err != nil {
		t.Fatalf("bind temporary compute role: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, cleanupErr := cleanupPool.Exec(cleanupCtx, `DELETE FROM iam.role_bindings WHERE role_id = $1::uuid`, revokedRoleID); cleanupErr != nil {
			t.Errorf("delete temporary compute role bindings: %v", cleanupErr)
			return
		}
		if _, cleanupErr := cleanupPool.Exec(cleanupCtx, `DELETE FROM iam.roles WHERE id = $1::uuid`, revokedRoleID); cleanupErr != nil {
			t.Errorf("delete temporary compute role: %v", cleanupErr)
		}
	})
	if _, err := repository.ReserveResources(ctx, revokedPermissionUserID, organization.ID, project.ID,
		first.IdempotencyKey, request, 5*time.Minute,
	); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("authorized cross-actor idempotency reuse error = %v, want ErrIdempotencyConflict", err)
	}
	revokedReservation, err := repository.ReserveResources(ctx, revokedPermissionUserID, organization.ID, project.ID,
		"revoked-compute-"+suffix,
		[]ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 1}}, 5*time.Minute,
	)
	if err != nil {
		t.Fatalf("create reservation before permission revocation: %v", err)
	}
	if _, err := cleanupPool.Exec(ctx, `DELETE FROM iam.role_bindings WHERE role_id = $1::uuid`, revokedRoleID); err != nil {
		t.Fatalf("revoke temporary compute role: %v", err)
	}
	if _, err := repository.ReserveResources(ctx, revokedPermissionUserID, organization.ID, project.ID,
		revokedReservation.IdempotencyKey,
		[]ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 1}}, 5*time.Minute,
	); !errors.Is(err, ErrForbidden) {
		t.Fatalf("idempotent replay after permission revocation error = %v, want ErrForbidden", err)
	}
	if _, err := repository.CommitReservation(ctx, revokedPermissionUserID, organization.ID, revokedReservation.ID, "revoked-test"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("commit after resource permission revocation error = %v, want ErrForbidden", err)
	}
	if _, err := repository.ReleaseReservation(ctx, revokedPermissionUserID, organization.ID, revokedReservation.ID); err != nil {
		t.Fatalf("release reservation after resource permission revocation: %v", err)
	}

	quotaOnlyViews, err := repository.List(ctx, quotaReaderID, organization.ID, project.ID)
	if err != nil {
		t.Fatalf("list quotas as quota-only reader: %v", err)
	}
	quotaOnly := findQuota(t, quotaOnlyViews, "compute.vcpu")
	if quotaOnly.OrganizationLimit == nil || *quotaOnly.OrganizationLimit != 4 ||
		quotaOnly.ProjectLimit == nil || *quotaOnly.ProjectLimit != 3 ||
		quotaOnly.EffectiveLimit == nil || *quotaOnly.EffectiveLimit != 3 ||
		quotaOnly.Allocated != nil || quotaOnly.Reserved != nil || quotaOnly.Available != nil ||
		quotaOnly.OrganizationAllocated != nil || quotaOnly.OrganizationReserved != nil {
		t.Fatalf("quota-only reader received unexpected data: %+v", quotaOnly)
	}
	if count := countVisibleQuotaRows(t, ctx, apiPool, quotaReaderID, organization.ID, "quotas.reservation_groups"); count != 0 {
		t.Fatalf("quota-only reader can see %d reservation groups; want 0", count)
	}
	if count := countVisibleQuotaRows(t, ctx, apiPool, quotaReaderID, organization.ID, "quotas.reservation_items"); count != 0 {
		t.Fatalf("quota-only reader can see %d reservation items; want 0", count)
	}
	if _, err := repository.ReserveResources(ctx, quotaReaderID, organization.ID, project.ID,
		first.IdempotencyKey, request, 5*time.Minute,
	); !errors.Is(err, ErrForbidden) {
		t.Fatalf("unauthorized cross-actor idempotency reuse error = %v, want ErrForbidden", err)
	}

	usageOnlyViews, err := repository.List(ctx, usageReaderID, organization.ID, project.ID)
	if err != nil {
		t.Fatalf("list usage as usage-only reader: %v", err)
	}
	usageOnly := findQuota(t, usageOnlyViews, "compute.vcpu")
	if usageOnly.ProjectLimit != nil || usageOnly.OrganizationLimit != nil ||
		usageOnly.Allocated == nil || *usageOnly.Allocated != 0 ||
		usageOnly.Reserved == nil || *usageOnly.Reserved != 2 || usageOnly.Available != nil {
		t.Fatalf("usage-only reader received unexpected data: %+v", usageOnly)
	}
	if count := countVisibleQuotaRows(t, ctx, apiPool, usageReaderID, organization.ID, "quotas.reservation_groups"); count < 1 {
		t.Fatalf("usage-only reader can see %d reservation groups; want at least 1", count)
	}
	if count := countVisibleQuotaRows(t, ctx, apiPool, usageReaderID, organization.ID, "quotas.reservation_items"); count < 1 {
		t.Fatalf("usage-only reader can see %d reservation items; want at least 1", count)
	}
	if _, err := repository.SetLimit(ctx, userID, organization.ID, project.ID, "compute.vcpu", 4); err != nil {
		t.Fatalf("restore project vCPU limit: %v", err)
	}

	// An organization quota manager must be able to set a project override
	// without also having project membership or projects.read. This verifies
	// the narrowly scoped is_active_quota_project SECURITY DEFINER helper.
	quotaManagerID := createTestIdentity("org-quota-manager", "Organization Quota Manager")
	if _, err := cleanupPool.Exec(ctx, `
INSERT INTO tenancy.organization_memberships (organization_id, user_id, status)
VALUES ($1::uuid, $2::uuid, 'active')
`, organization.ID, quotaManagerID); err != nil {
		t.Fatalf("create organization quota manager membership: %v", err)
	}
	var quotaManagerRoleID string
	if err := cleanupPool.QueryRow(ctx, `
INSERT INTO iam.roles (scope_type, role_key, display_name, is_system)
VALUES ('organization', $1, 'Quota Manager', FALSE)
RETURNING id::text
`, "quota-manager-"+suffix).Scan(&quotaManagerRoleID); err != nil {
		t.Fatalf("create organization quota manager role: %v", err)
	}
	if _, err := cleanupPool.Exec(ctx, `
INSERT INTO iam.role_permissions (scope_type, role_id, permission_key)
VALUES ('organization', $1::uuid, 'quotas.manage')
`, quotaManagerRoleID); err != nil {
		t.Fatalf("grant organization quotas.manage: %v", err)
	}
	if _, err := cleanupPool.Exec(ctx, `
INSERT INTO iam.role_bindings (
    organization_id, project_id, user_id, scope_type, role_id, granted_by_user_id
) VALUES ($1::uuid, NULL, $2::uuid, 'organization', $3::uuid, $4::uuid)
`, organization.ID, quotaManagerID, quotaManagerRoleID, userID); err != nil {
		t.Fatalf("bind organization quota manager role: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
			`DELETE FROM iam.role_bindings WHERE role_id = $1::uuid`, quotaManagerRoleID,
		); cleanupErr != nil {
			t.Errorf("delete organization quota manager binding: %v", cleanupErr)
			return
		}
		if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
			`DELETE FROM iam.roles WHERE id = $1::uuid`, quotaManagerRoleID,
		); cleanupErr != nil {
			t.Errorf("delete organization quota manager role: %v", cleanupErr)
		}
	})
	managerReservation, err := repository.ReserveResources(ctx, userID, organization.ID, project.ID,
		"manager-release-"+suffix,
		[]ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 1}}, 5*time.Minute)
	if err != nil {
		t.Fatalf("create reservation for organization manager transition test: %v", err)
	}
	managerReleased, err := repository.ReleaseReservation(ctx, quotaManagerID, organization.ID, managerReservation.ID)
	if err != nil {
		t.Fatalf("organization quota manager release reservation without project membership: %v", err)
	}
	if managerReleased.Status != "released" || managerReleased.CreatedByUserID != userID || len(managerReleased.Items) != 1 {
		t.Fatalf("unexpected organization manager release result: %+v", managerReleased)
	}

	managedLimit, err := repository.SetLimit(ctx, quotaManagerID, organization.ID, project.ID, "compute.vcpu", 3)
	if err != nil {
		t.Fatalf("organization quota manager set project limit without project membership: %v", err)
	}
	if managedLimit.ProjectLimit == nil || *managedLimit.ProjectLimit != 3 ||
		managedLimit.OrganizationLimit == nil || *managedLimit.OrganizationLimit != 4 ||
		managedLimit.EffectiveLimit == nil || *managedLimit.EffectiveLimit != 3 ||
		managedLimit.Available == nil || *managedLimit.Available != 1 {
		t.Fatalf("organization quota manager received unexpected effective quota: %+v", managedLimit)
	}
	if _, err := repository.SetLimit(ctx, userID, organization.ID, project.ID, "compute.vcpu", 4); err != nil {
		t.Fatalf("restore project vCPU limit after organization manager test: %v", err)
	}

	var outsiderID string
	if err := apiPool.QueryRow(ctx, `
INSERT INTO identity.users (issuer, subject, email, email_verified, display_name)
VALUES ($1, $2, $3, TRUE, 'Quota Isolation Outsider')
RETURNING id::text
`, issuer, "quota-outsider-"+suffix, "quota-outsider-"+suffix+"@example.test").Scan(&outsiderID); err != nil {
		t.Fatalf("create quota isolation outsider: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, cleanupErr := cleanupPool.Exec(cleanupCtx,
			`DELETE FROM identity.users WHERE id = $1::uuid`, outsiderID,
		); cleanupErr != nil {
			t.Errorf("delete quota isolation outsider: %v", cleanupErr)
		}
	})
	outsiderViews, err := repository.List(ctx, outsiderID, organization.ID, project.ID)
	if err != nil {
		t.Fatalf("list another tenant's quota view: %v", err)
	}
	outsiderVCPU := findQuota(t, outsiderViews, "compute.vcpu")
	if outsiderVCPU.OrganizationLimit != nil || outsiderVCPU.ProjectLimit != nil ||
		outsiderVCPU.EffectiveLimit != nil || outsiderVCPU.Allocated != nil || outsiderVCPU.Reserved != nil ||
		outsiderVCPU.OrganizationAllocated != nil || outsiderVCPU.OrganizationReserved != nil {
		t.Fatalf("cross-tenant quota data leaked to outsider: %+v", outsiderVCPU)
	}

	committed, err := repository.CommitReservation(ctx, userID, organization.ID, first.ID, "vm-test-"+suffix)
	if err != nil {
		t.Fatalf("commit reservation: %v", err)
	}
	if committed.Status != "committed" {
		t.Fatalf("commit status = %q, want committed", committed.Status)
	}
	released, err := repository.ReleaseReservation(ctx, userID, organization.ID, first.ID)
	if err != nil {
		t.Fatalf("release committed reservation: %v", err)
	}
	if released.Status != "released" {
		t.Fatalf("release status = %q, want released", released.Status)
	}

	if _, err := repository.ReserveResources(ctx, userID, organization.ID, project.ID, "quota-overflow-"+suffix,
		[]ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 5}}, 5*time.Minute); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("quota overflow error = %v, want ErrQuotaExceeded", err)
	}

	expiring, err := repository.ReserveResources(ctx, userID, organization.ID, project.ID, "expire-reservation-"+suffix,
		[]ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 1}}, 5*time.Minute)
	if err != nil {
		t.Fatalf("create expiring reservation: %v", err)
	}
	if _, err := cleanupPool.Exec(ctx, `
UPDATE quotas.reservation_groups
SET expires_at = statement_timestamp() - interval '1 second'
WHERE id = $1::uuid
`, expiring.ID); err != nil {
		t.Fatalf("make reservation expired: %v", err)
	}
	// An idempotent replay of an expired reservation must sweep it and return
	// the terminal status rather than leaving its counters reserved.
	replayedExpired, err := repository.ReserveResources(ctx, userID, organization.ID, project.ID,
		expiring.IdempotencyKey,
		[]ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 1}}, 5*time.Minute,
	)
	if err != nil {
		t.Fatalf("replay expired reservation: %v", err)
	}
	if replayedExpired.ID != expiring.ID || replayedExpired.Status != "expired" {
		t.Fatalf("expired idempotent replay = %+v, want original expired reservation", replayedExpired)
	}
	// A new reservation lazily sweeps stale reservations before checking
	// capacity, so abandoned reservations cannot hold quota indefinitely.
	postExpiry, err := repository.ReserveResources(ctx, userID, organization.ID, project.ID,
		"post-expiry-"+suffix,
		[]ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 4}}, 5*time.Minute)
	if err != nil {
		t.Fatalf("reserve capacity after lazy expiry sweep: %v", err)
	}
	if postExpiry.Status != "reserved" {
		t.Fatalf("post-expiry reservation status = %q, want reserved", postExpiry.Status)
	}
	if _, err := repository.ReleaseReservation(ctx, userID, organization.ID, postExpiry.ID); err != nil {
		t.Fatalf("release post-expiry reservation: %v", err)
	}
	var expiredStatus string
	if err := cleanupPool.QueryRow(ctx,
		`SELECT status FROM quotas.reservation_groups WHERE id = $1::uuid`, expiring.ID,
	).Scan(&expiredStatus); err != nil {
		t.Fatalf("inspect lazily expired reservation: %v", err)
	}
	if expiredStatus != "expired" {
		t.Fatalf("lazily expired reservation status = %q, want expired", expiredStatus)
	}

	// Exercise the explicit bounded expiry operation used by a future scheduler.
	expiringAgain, err := repository.ReserveResources(ctx, userID, organization.ID, project.ID,
		"expire-worker-"+suffix,
		[]ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 1}}, 5*time.Minute)
	if err != nil {
		t.Fatalf("create scheduler-expiry reservation: %v", err)
	}
	if _, err := cleanupPool.Exec(ctx, `
UPDATE quotas.reservation_groups
SET expires_at = statement_timestamp() - interval '1 second'
WHERE id = $1::uuid
`, expiringAgain.ID); err != nil {
		t.Fatalf("mark scheduler reservation expired: %v", err)
	}
	expiredCount, err := repository.ExpireReservations(ctx, userID, organization.ID, 20)
	if err != nil {
		t.Fatalf("expire reservations: %v", err)
	}
	if expiredCount != 1 {
		t.Fatalf("expired reservations = %d, want 1", expiredCount)
	}

	// Two concurrent 3-vCPU reservations cannot both fit into the 4-vCPU cap.
	start := make(chan struct{})
	var wait sync.WaitGroup
	var mu sync.Mutex
	successes := 0
	var unexpected []error
	for i := 0; i < 2; i++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			<-start
			key := fmt.Sprintf("parallel-%d-%s", index, suffix)
			_, reserveErr := repository.ReserveResources(ctx, userID, organization.ID, project.ID, key,
				[]ResourceRequest{{ResourceKey: "compute.vcpu", Quantity: 3}}, 5*time.Minute)
			mu.Lock()
			defer mu.Unlock()
			if reserveErr == nil {
				successes++
			} else if !errors.Is(reserveErr, ErrQuotaExceeded) {
				unexpected = append(unexpected, reserveErr)
			}
		}(i)
	}
	close(start)
	wait.Wait()
	if len(unexpected) > 0 {
		t.Fatalf("unexpected concurrent reservation errors: %v", unexpected)
	}
	if successes != 1 {
		t.Fatalf("concurrent reservation successes = %d, want exactly 1", successes)
	}

	// The API must never mutate the accounting ledger directly or call the
	// low-level RLS helper; both boundaries are checked at the DB role level.
	var canUpdateUsage, canMutateReservationGroups, canMutateReservationItems bool
	var canDeleteQuotaLimits, canUpdateQuotaHardLimit, canUpdateQuotaCreator bool
	var canExecuteLowLevel, canExecuteSafeWrapper, canExecuteExpiryHelper bool
	if err := apiPool.QueryRow(ctx, `
SELECT
    has_table_privilege(current_user, 'quotas.usage', 'UPDATE'),
    has_table_privilege(current_user, 'quotas.limits', 'DELETE'),
    has_column_privilege(current_user, 'quotas.limits', 'hard_limit', 'UPDATE'),
    has_column_privilege(current_user, 'quotas.limits', 'created_by_user_id', 'UPDATE'),
    (has_table_privilege(current_user, 'quotas.reservation_groups', 'INSERT')
        OR has_table_privilege(current_user, 'quotas.reservation_groups', 'UPDATE')
        OR has_table_privilege(current_user, 'quotas.reservation_groups', 'DELETE')),
    (has_table_privilege(current_user, 'quotas.reservation_items', 'INSERT')
        OR has_table_privilege(current_user, 'quotas.reservation_items', 'UPDATE')
        OR has_table_privilege(current_user, 'quotas.reservation_items', 'DELETE')),
    has_function_privilege(current_user, 'app_private.has_project_permission(uuid,uuid,text)', 'EXECUTE'),
    has_function_privilege(current_user, 'app_private.can_read_project_quotas(uuid,uuid)', 'EXECUTE'),
    has_function_privilege(current_user, 'quotas.expire_due_reservations(uuid,integer)', 'EXECUTE')
`).Scan(
		&canUpdateUsage,
		&canDeleteQuotaLimits,
		&canUpdateQuotaHardLimit,
		&canUpdateQuotaCreator,
		&canMutateReservationGroups,
		&canMutateReservationItems,
		&canExecuteLowLevel,
		&canExecuteSafeWrapper,
		&canExecuteExpiryHelper,
	); err != nil {
		t.Fatalf("inspect quota privilege boundaries: %v", err)
	}
	if canUpdateUsage || canDeleteQuotaLimits || !canUpdateQuotaHardLimit || canUpdateQuotaCreator ||
		canMutateReservationGroups || canMutateReservationItems ||
		canExecuteLowLevel || !canExecuteSafeWrapper || canExecuteExpiryHelper {
		t.Fatalf("unexpected API privilege: usage_update=%v quota_limit_delete=%v quota_limit_update=%v quota_creator_update=%v group_mutation=%v item_mutation=%v low_level_helper_execute=%v safe_wrapper_execute=%v internal_expiry_execute=%v",
			canUpdateUsage, canDeleteQuotaLimits, canUpdateQuotaHardLimit, canUpdateQuotaCreator,
			canMutateReservationGroups, canMutateReservationItems,
			canExecuteLowLevel, canExecuteSafeWrapper, canExecuteExpiryHelper)
	}

	// Verify that the direct mutation attempt is rejected by PostgreSQL.
	_, err = apiPool.Exec(ctx, `UPDATE quotas.usage SET allocated = 999 WHERE organization_id = $1::uuid`, organization.ID)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("direct quota usage update error = %v, want SQLSTATE 42501", err)
	}
}

func countVisibleQuotaRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool, userID, organizationID, table string) int64 {
	t.Helper()
	if table != "quotas.reservation_groups" && table != "quotas.reservation_items" {
		t.Fatalf("unsupported quota test table %q", table)
	}
	tx, err := dbscope.BeginTenantTx(ctx, pool, userID, organizationID)
	if err != nil {
		t.Fatalf("begin scoped quota visibility query: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var count int64
	query := "SELECT count(*) FROM " + table + " WHERE organization_id = $1::uuid"
	if err := tx.QueryRow(ctx, query, organizationID).Scan(&count); err != nil {
		t.Fatalf("count visible rows in %s: %v", table, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit scoped quota visibility query: %v", err)
	}
	return count
}

func findQuota(t *testing.T, views []QuotaView, key string) QuotaView {
	t.Helper()
	for _, view := range views {
		if view.ResourceKey == key {
			return view
		}
	}
	t.Fatalf("quota %q not found in %+v", key, views)
	return QuotaView{}
}

func openQuotaPool(t *testing.T, ctx context.Context, url, expectedSession, expectedCurrent string) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("create quota integration pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping quota integration pool: %v", err)
	}
	var sessionUser, currentUser string
	if err := pool.QueryRow(ctx, `SELECT session_user::text, current_user::text`).Scan(&sessionUser, &currentUser); err != nil {
		t.Fatalf("inspect quota integration database role: %v", err)
	}
	if sessionUser != expectedSession || currentUser != expectedCurrent {
		t.Fatalf("unexpected quota database role: session=%q current=%q want session=%q current=%q", sessionUser, currentUser, expectedSession, expectedCurrent)
	}
	return pool
}
