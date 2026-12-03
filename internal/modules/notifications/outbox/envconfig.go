package outbox

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type RuntimeConfig struct {
	SMTP   SMTPConfig
	Worker WorkerConfig
}

func LoadRuntimeConfig(appEnv string) (RuntimeConfig, error) {
	appEnv = strings.ToLower(strings.TrimSpace(appEnv))
	development := appEnv == "development"
	requireTLS, err := boolEnv("SMTP_REQUIRE_STARTTLS", !development)
	if err != nil {
		return RuntimeConfig{}, err
	}
	allowInsecure, err := boolEnv("SMTP_ALLOW_INSECURE", development)
	if err != nil {
		return RuntimeConfig{}, err
	}
	if !development && (!requireTLS || allowInsecure) {
		return RuntimeConfig{}, fmt.Errorf("non-development environments must require SMTP STARTTLS and disallow insecure SMTP")
	}

	publicURL := stringEnv("PUBLIC_APP_URL", "http://127.0.0.1:5173")
	parsedURL, err := url.Parse(publicURL)
	if err != nil || !parsedURL.IsAbs() || parsedURL.Host == "" || parsedURL.User != nil || parsedURL.RawQuery != "" || parsedURL.Fragment != "" {
		return RuntimeConfig{}, fmt.Errorf("PUBLIC_APP_URL must be an absolute base URL without query or fragment")
	}
	if !development && parsedURL.Scheme != "https" {
		return RuntimeConfig{}, fmt.Errorf("PUBLIC_APP_URL must use HTTPS outside development")
	}

	poll, err := durationEnv("OUTBOX_POLL_INTERVAL", 2*time.Second)
	if err != nil {
		return RuntimeConfig{}, err
	}
	lease, err := durationEnv("OUTBOX_LEASE_DURATION", 2*time.Minute)
	if err != nil {
		return RuntimeConfig{}, err
	}
	timeout, err := durationEnv("SMTP_TIMEOUT", 10*time.Second)
	if err != nil {
		return RuntimeConfig{}, err
	}
	batch, err := intEnv("OUTBOX_BATCH_SIZE", 10)
	if err != nil {
		return RuntimeConfig{}, err
	}
	baseRetry, err := durationEnv("OUTBOX_BASE_RETRY_DELAY", 5*time.Second)
	if err != nil {
		return RuntimeConfig{}, err
	}
	maxRetry, err := durationEnv("OUTBOX_MAX_RETRY_DELAY", time.Hour)
	if err != nil {
		return RuntimeConfig{}, err
	}
	if batch < 1 || batch > 100 {
		return RuntimeConfig{}, fmt.Errorf("OUTBOX_BATCH_SIZE must be between 1 and 100")
	}
	if timeout < time.Second || timeout > 2*time.Minute {
		return RuntimeConfig{}, fmt.Errorf("SMTP_TIMEOUT must be between 1s and 2m")
	}
	if poll < 100*time.Millisecond || poll > time.Minute {
		return RuntimeConfig{}, fmt.Errorf("OUTBOX_POLL_INTERVAL must be between 100ms and 1m")
	}
	if lease < time.Duration(batch)*timeout+15*time.Second {
		return RuntimeConfig{}, fmt.Errorf("OUTBOX_LEASE_DURATION must exceed batch size multiplied by SMTP_TIMEOUT, plus 15s")
	}
	if baseRetry < time.Second || maxRetry < baseRetry {
		return RuntimeConfig{}, fmt.Errorf("OUTBOX retry delays must be at least 1s and maximum must not be below base")
	}

	workerID := strings.TrimSpace(os.Getenv("OUTBOX_WORKER_ID"))
	if workerID == "" {
		hostname, hostErr := os.Hostname()
		if hostErr != nil || strings.TrimSpace(hostname) == "" {
			hostname = "mycloud-worker"
		}
		workerID = fmt.Sprintf("%s-%d", hostname, os.Getpid())
	}

	return RuntimeConfig{
		SMTP: SMTPConfig{
			Address:         stringEnv("SMTP_ADDR", "127.0.0.1:1025"),
			From:            stringEnv("SMTP_FROM", "no-reply@mycloud.local"),
			Username:        strings.TrimSpace(os.Getenv("SMTP_USERNAME")),
			Password:        os.Getenv("SMTP_PASSWORD"),
			RequireSTARTTLS: requireTLS,
			AllowInsecure:   allowInsecure,
			Timeout:         timeout,
		},
		Worker: WorkerConfig{
			WorkerID:          workerID,
			PublicAppURL:      publicURL,
			BatchSize:         batch,
			PollInterval:      poll,
			LeaseDuration:     lease,
			BaseRetryDelay:    baseRetry,
			MaximumRetryDelay: maxRetry,
		},
	}, nil
}

func boolEnv(key string, fallback bool) (bool, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("%s must be a boolean: %w", key, err)
	}
	return parsed, nil
}

func intEnv(key string, fallback int) (int, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return parsed, nil
}

func durationEnv(key string, fallback time.Duration) (time.Duration, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(value)
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration", key)
	}
	return parsed, nil
}

func stringEnv(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
