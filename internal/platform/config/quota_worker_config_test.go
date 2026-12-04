package config

import "testing"

func TestLoadForQuotaWorkerDoesNotRequireOIDCOrInvitationEncryption(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("QUOTA_WORKER_DATABASE_URL", "postgres://quota-worker:pass@localhost:5432/db?sslmode=disable")
	t.Setenv("OIDC_ISSUER_URL", "")
	t.Setenv("OIDC_AUDIENCE", "")
	t.Setenv("OIDC_ALLOWED_CLIENT_IDS", "")
	cfg, err := LoadForQuotaWorker()
	if err != nil {
		t.Fatalf("LoadForQuotaWorker() error = %v", err)
	}
	if cfg.DatabaseURL != "postgres://quota-worker:pass@localhost:5432/db?sslmode=disable" {
		t.Fatalf("quota worker database URL = %q, want dedicated quota worker URL", cfg.DatabaseURL)
	}
	if len(cfg.InvitationEncryptionKey) != 0 {
		t.Fatal("quota expiry worker should not load invitation encryption material even when configured")
	}
}

func TestLoadForQuotaWorkerWorksWithoutInvitationEncryptionKey(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("QUOTA_WORKER_DATABASE_URL", "postgres://quota-worker:pass@localhost:5432/db?sslmode=disable")
	t.Setenv("INVITATION_ENCRYPTION_KEY", "")
	if _, err := LoadForQuotaWorker(); err != nil {
		t.Fatalf("LoadForQuotaWorker() should not require invitation encryption: %v", err)
	}
}

func TestLoadForQuotaWorkerRequiresDedicatedDatabaseURL(t *testing.T) {
	setBaseEnv(t)
	t.Setenv("QUOTA_WORKER_DATABASE_URL", "")
	t.Setenv("INVITATION_ENCRYPTION_KEY", "")

	if _, err := LoadForQuotaWorker(); err == nil {
		t.Fatal("expected missing QUOTA_WORKER_DATABASE_URL error")
	}
}
