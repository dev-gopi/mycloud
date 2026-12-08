package config

import (
	"path/filepath"
	"testing"
)

func setBaseEnv(t *testing.T) {
	t.Helper()
	t.Setenv("APP_ENV", "development")
	t.Setenv("HTTP_ADDR", "")
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("DATABASE_URL", "postgres://user:pass@localhost:5432/db?sslmode=disable")
	t.Setenv("OUTBOX_DATABASE_URL", "postgres://worker:pass@localhost:5432/db?sslmode=disable")
	t.Setenv("DB_MAX_CONNS", "")
	t.Setenv("OIDC_ISSUER_URL", "http://127.0.0.1:18081/realms/mycloud")
	t.Setenv("OIDC_AUDIENCE", "mycloud-api")
	t.Setenv("OIDC_ALLOWED_CLIENT_IDS", "mycloud-web")
	t.Setenv("INVITATION_ENCRYPTION_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	t.Setenv("INVITATION_ENCRYPTION_KEY_ID", "test-v1")
}

func TestLoadRequiresDatabaseURL(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("DATABASE_URL", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected DATABASE_URL validation error")
	}
}

func TestLoadDefaults(t *testing.T) {
	setBaseEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.HTTPAddr != "127.0.0.1:8080" {
		t.Fatalf("unexpected HTTPAddr: %q", cfg.HTTPAddr)
	}
	if cfg.DBMaxConns != 20 {
		t.Fatalf("unexpected DBMaxConns: %d", cfg.DBMaxConns)
	}
	if cfg.OIDCAudience != "mycloud-api" {
		t.Fatalf("unexpected OIDC audience: %q", cfg.OIDCAudience)
	}
	if len(cfg.OIDCAllowedClientIDs) != 1 || cfg.OIDCAllowedClientIDs[0] != "mycloud-web" {
		t.Fatalf("unexpected allowed clients: %#v", cfg.OIDCAllowedClientIDs)
	}
}

func TestLoadDefaultsImageStoreForDevelopment(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("IMAGE_STORE_DIR", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.ImageStoreDir != filepath.Join(".dev", "image-store") {
		t.Fatalf("ImageStoreDir = %q, want development default", cfg.ImageStoreDir)
	}
}

func TestLoadUsesProductionImageStoreDefault(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("OIDC_ISSUER_URL", "https://identity.example.test/realms/mycloud")
	t.Setenv("IMAGE_STORE_DIR", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.ImageStoreDir != "/var/lib/mycloud/image-store" {
		t.Fatalf("ImageStoreDir = %q, want production default", cfg.ImageStoreDir)
	}
}

func TestLoadUsesExplicitImageStoreDirectory(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("IMAGE_STORE_DIR", "/srv/mycloud/images")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.ImageStoreDir != "/srv/mycloud/images" {
		t.Fatalf("ImageStoreDir = %q, want configured directory", cfg.ImageStoreDir)
	}
}

func TestLoadUsesExplicitHTTPAddr(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("HTTP_ADDR", "127.0.0.1:8082")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.HTTPAddr != "127.0.0.1:8082" {
		t.Fatalf("unexpected HTTPAddr: %q", cfg.HTTPAddr)
	}
}

func TestLoadRejectsHTTPIssuerOutsideDevelopment(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("APP_ENV", "production")
	if _, err := Load(); err == nil {
		t.Fatal("expected HTTP issuer to be rejected outside development")
	}
}

func TestLoadRejectsMissingOIDCAudience(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("OIDC_AUDIENCE", "")
	if _, err := Load(); err == nil {
		t.Fatal("expected missing OIDC audience to be rejected")
	}
}

func TestLoadRejectsInvalidInvitationEncryptionKey(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("INVITATION_ENCRYPTION_KEY", "not-a-valid-32-byte-key")
	if _, err := Load(); err == nil {
		t.Fatal("expected invalid invitation encryption key to be rejected")
	}
}

func TestLoadForWorkerDoesNotRequireOIDCSettings(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("OIDC_ISSUER_URL", "")
	t.Setenv("OIDC_AUDIENCE", "")
	t.Setenv("OIDC_ALLOWED_CLIENT_IDS", "")

	cfg, err := LoadForWorker()
	if err != nil {
		t.Fatalf("LoadForWorker() error = %v", err)
	}
	if cfg.DatabaseURL != "postgres://worker:pass@localhost:5432/db?sslmode=disable" {
		t.Fatalf("worker database URL = %q, want dedicated worker URL", cfg.DatabaseURL)
	}
	if len(cfg.InvitationEncryptionKey) != 32 {
		t.Fatal("worker configuration must still require invitation encryption key")
	}
}

func TestLoadForWorkerRequiresDedicatedDatabaseURL(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("OUTBOX_DATABASE_URL", "")

	if _, err := LoadForWorker(); err == nil {
		t.Fatal("expected missing OUTBOX_DATABASE_URL error")
	}
}
