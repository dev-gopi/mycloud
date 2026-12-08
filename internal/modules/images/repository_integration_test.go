package images

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestImageCatalogueRLSAndImmutableVersionsIntegration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	apiURL := os.Getenv("MYCLOUD_TEST_DATABASE_URL")
	if apiURL == "" {
		t.Skip("set MYCLOUD_TEST_DATABASE_URL to run PostgreSQL image catalogue integration tests")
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
	createUser := func(label string) string {
		t.Helper()
		var userID string
		subject := label + "-" + suffix
		if err := apiPool.QueryRow(ctx, `
INSERT INTO identity.users(issuer,subject,email,email_verified,display_name)
VALUES('https://images-test.invalid',$1,$2,TRUE,$3)
RETURNING id::text`, subject, subject+"@example.test", "Image Integration "+label).Scan(&userID); err != nil {
			t.Fatalf("create %s identity: %v", label, err)
		}
		return userID
	}
	ownerID := createUser("owner")
	otherOwnerID := createUser("other-owner")
	var organizationID, otherOrganizationID string
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		for _, organization := range []string{organizationID, otherOrganizationID} {
			if organization != "" {
				_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM iam.role_bindings WHERE organization_id=$1::uuid`, organization)
				_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM tenancy.projects WHERE organization_id=$1::uuid`, organization)
				_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM tenancy.organizations WHERE id=$1::uuid`, organization)
			}
		}
		if ownerID != "" {
			_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM identity.users WHERE id=$1::uuid`, ownerID)
		}
		if otherOwnerID != "" {
			_, _ = cleanupPool.Exec(cleanupCtx, `DELETE FROM identity.users WHERE id=$1::uuid`, otherOwnerID)
		}
	})

	tenancyRepository := tenancy.NewRepository(apiPool)
	organization, err := tenancyRepository.CreateOrganization(ctx, ownerID, "Image Catalogue "+suffix, "image-catalogue-"+suffix)
	if err != nil {
		t.Fatalf("create image organization: %v", err)
	}
	organizationID = organization.ID
	otherOrganization, err := tenancyRepository.CreateOrganization(ctx, otherOwnerID, "Other Image Catalogue "+suffix, "other-image-catalogue-"+suffix)
	if err != nil {
		t.Fatalf("create second image organization: %v", err)
	}
	otherOrganizationID = otherOrganization.ID

	repository := NewRepository(apiPool)
	imageStore, err := NewFileStore(filepath.Join(t.TempDir(), "image-store"))
	if err != nil {
		t.Fatalf("create image store: %v", err)
	}
	service := NewService(repository, imageStore)
	image, err := service.Create(ctx, ownerID, organizationID, CreateInput{
		Name: "Ubuntu Integration", Slug: "ubuntu-integration", Description: "Integration test image",
	})
	if err != nil {
		t.Fatalf("create image catalogue entry: %v", err)
	}

	payload := append([]byte("QFI\xfb"), []byte("image-integration-payload")...)
	source := filepath.Join(t.TempDir(), "ubuntu.qcow2")
	if err := os.WriteFile(source, payload, 0600); err != nil {
		t.Fatal(err)
	}
	blob, err := imageStore.Import(ctx, source)
	if err != nil {
		t.Fatalf("import test image: %v", err)
	}
	version, err := service.RegisterVersion(ctx, ownerID, organizationID, image.ID, RegisterVersionInput{
		Version: "v1.0.0", Format: FormatQCOW2, Architecture: "x86_64", MinimumDiskGiB: 20,
		SizeBytes: blob.SizeBytes, SHA256Digest: blob.SHA256Digest,
	})
	if err != nil {
		t.Fatalf("register image version: %v", err)
	}
	if version.Status != VersionDraft {
		t.Fatalf("registered image status=%q, want draft", version.Status)
	}
	published, err := service.PublishVersion(ctx, ownerID, organizationID, image.ID, version.ID)
	if err != nil {
		t.Fatalf("publish verified image version: %v", err)
	}
	if published.Status != VersionPublished || published.PublishedAt == nil {
		t.Fatalf("published image version has unexpected state: %+v", published)
	}

	listed, err := service.List(ctx, ownerID, organizationID)
	if err != nil || len(listed) != 1 || listed[0].ID != image.ID {
		t.Fatalf("list organization images: items=%+v error=%v", listed, err)
	}
	if _, err := service.Get(ctx, otherOwnerID, otherOrganizationID, image.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-organization image read error=%v, want not found", err)
	}
	if _, err := service.DeprecateVersion(ctx, ownerID, organizationID, image.ID, version.ID); err != nil {
		t.Fatalf("deprecate published image version: %v", err)
	}
	if _, err := service.PublishVersion(ctx, ownerID, organizationID, image.ID, version.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("republish deprecated image error=%v, want conflict", err)
	}

	if _, err := apiPool.Exec(ctx, `DELETE FROM images.versions WHERE id=$1::uuid`, version.ID); err == nil {
		t.Fatal("mycloud_app unexpectedly deleted an immutable image version")
	}
	if _, err := apiPool.Exec(ctx, `UPDATE images.versions SET sha256_digest=$2 WHERE id=$1::uuid`, version.ID, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"); err == nil {
		t.Fatal("mycloud_app unexpectedly changed immutable image content identity")
	}
}
