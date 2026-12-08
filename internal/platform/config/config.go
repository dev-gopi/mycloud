package config

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	AppEnv                    string
	HTTPAddr                  string
	LogLevel                  string
	DatabaseURL               string
	ImageStoreDir             string
	DBMaxConns                int32
	DBConnectTimeout          time.Duration
	HTTPReadTimeout           time.Duration
	HTTPWriteTimeout          time.Duration
	HTTPIdleTimeout           time.Duration
	ShutdownTimeout           time.Duration
	OIDCIssuerURL             string
	OIDCAudience              string
	OIDCAllowedClientIDs      []string
	InvitationEncryptionKey   []byte
	InvitationEncryptionKeyID string
}

func Load() (Config, error) {
	return load(true, "DATABASE_URL", true)
}

// LoadForWorker loads shared database, environment, and invitation secret
// configuration without requiring API-only OIDC settings.
func LoadForWorker() (Config, error) {
	return load(false, "OUTBOX_DATABASE_URL", true)
}

// LoadForQuotaWorker loads the dedicated worker database URL without requiring
// OIDC settings or the invitation encryption key (the quota worker handles no
// encrypted invitation payloads).
func LoadForQuotaWorker() (Config, error) {
	return load(false, "QUOTA_WORKER_DATABASE_URL", false)
}

// LoadForProvisioningWorker uses the shared least-privilege background-worker
// login without requiring API OIDC or invitation-email encryption settings.
func LoadForProvisioningWorker() (Config, error) {
	return load(false, "OUTBOX_DATABASE_URL", false)
}

func load(requireOIDC bool, databaseEnv string, requireInvitationEncryptionKey bool) (Config, error) {
	maxConns, err := int32Env("DB_MAX_CONNS", 20)
	if err != nil {
		return Config{}, err
	}
	if maxConns < 1 {
		return Config{}, fmt.Errorf("DB_MAX_CONNS must be greater than zero")
	}

	appEnv := strings.ToLower(stringEnv("APP_ENV", "development"))
	issuer := strings.TrimRight(strings.TrimSpace(os.Getenv("OIDC_ISSUER_URL")), "/")
	audience := strings.TrimSpace(os.Getenv("OIDC_AUDIENCE"))
	allowedClients := csvEnv("OIDC_ALLOWED_CLIENT_IDS")
	var encryptionKeyRaw string
	if requireInvitationEncryptionKey {
		encryptionKeyRaw = strings.TrimSpace(os.Getenv("INVITATION_ENCRYPTION_KEY"))
	}
	encryptionKeyID := stringEnv("INVITATION_ENCRYPTION_KEY_ID", "local-v1")
	var invitationEncryptionKey []byte
	if requireInvitationEncryptionKey {
		if encryptionKeyRaw == "" {
			return Config{}, fmt.Errorf("INVITATION_ENCRYPTION_KEY is required and must contain 32 random bytes encoded as base64")
		}
		invitationEncryptionKey, err = base64.StdEncoding.DecodeString(encryptionKeyRaw)
		if err != nil || len(invitationEncryptionKey) != 32 {
			return Config{}, fmt.Errorf("INVITATION_ENCRYPTION_KEY must be standard base64 encoding of exactly 32 random bytes")
		}
	}
	if encryptionKeyID == "" || len(encryptionKeyID) > 64 {
		return Config{}, fmt.Errorf("INVITATION_ENCRYPTION_KEY_ID must contain between 1 and 64 characters")
	}

	cfg := Config{
		AppEnv:                    appEnv,
		HTTPAddr:                  stringEnv("HTTP_ADDR", "127.0.0.1:8080"),
		LogLevel:                  strings.ToLower(stringEnv("LOG_LEVEL", "info")),
		DatabaseURL:               strings.TrimSpace(os.Getenv(databaseEnv)),
		ImageStoreDir:             strings.TrimSpace(os.Getenv("IMAGE_STORE_DIR")),
		DBMaxConns:                maxConns,
		DBConnectTimeout:          5 * time.Second,
		HTTPReadTimeout:           10 * time.Second,
		HTTPWriteTimeout:          30 * time.Second,
		HTTPIdleTimeout:           60 * time.Second,
		ShutdownTimeout:           15 * time.Second,
		OIDCIssuerURL:             issuer,
		OIDCAudience:              audience,
		OIDCAllowedClientIDs:      allowedClients,
		InvitationEncryptionKey:   invitationEncryptionKey,
		InvitationEncryptionKeyID: encryptionKeyID,
	}

	if cfg.ImageStoreDir == "" {
		if cfg.AppEnv == "development" {
			cfg.ImageStoreDir = filepath.Join(".dev", "image-store")
		} else {
			cfg.ImageStoreDir = "/var/lib/mycloud/image-store"
		}
	}
	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("%s is required", databaseEnv)
	}
	if cfg.HTTPAddr == "" {
		return Config{}, fmt.Errorf("HTTP_ADDR cannot be empty")
	}
	if cfg.LogLevel != "debug" && cfg.LogLevel != "info" && cfg.LogLevel != "warn" && cfg.LogLevel != "error" {
		return Config{}, fmt.Errorf("LOG_LEVEL must be one of debug, info, warn, error")
	}
	if requireOIDC {
		if err := validateIssuerURL(cfg.OIDCIssuerURL, cfg.AppEnv); err != nil {
			return Config{}, err
		}
		if cfg.OIDCAudience == "" {
			return Config{}, fmt.Errorf("OIDC_AUDIENCE is required")
		}
		if len(cfg.OIDCAllowedClientIDs) == 0 {
			return Config{}, fmt.Errorf("OIDC_ALLOWED_CLIENT_IDS must contain at least one client ID")
		}
	}
	return cfg, nil
}

func validateIssuerURL(raw, appEnv string) error {
	if raw == "" {
		return fmt.Errorf("OIDC_ISSUER_URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("OIDC_ISSUER_URL must be an absolute URL without userinfo, query, or fragment")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && appEnv == "development") {
		return fmt.Errorf("OIDC_ISSUER_URL must use HTTPS outside development")
	}
	return nil
}

func csvEnv(key string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	result := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		value := strings.TrimSpace(part)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func stringEnv(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func int32Env(key string, fallback int32) (int32, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseInt(value, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("%s must be a 32-bit integer: %w", key, err)
	}
	return int32(parsed), nil
}
