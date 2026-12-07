package provisioning

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

func LoadConfig() (Config, bool, error) {
	host, _ := os.Hostname()
	if host == "" {
		host = "mycloud-worker"
	}
	workerID := strings.TrimSpace(os.Getenv("PROVISIONING_WORKER_ID"))
	if workerID == "" {
		workerID = fmt.Sprintf("%s-%d", host, os.Getpid())
	}
	cfg := Config{WorkerID: workerID, PollInterval: 5 * time.Second, LeaseDuration: 2 * time.Minute, RetryBase: 5 * time.Second, RetryMaximum: 5 * time.Minute, BatchSize: 10}
	var err error
	if cfg.PollInterval, err = durationEnv("PROVISIONING_POLL_INTERVAL", cfg.PollInterval); err != nil {
		return Config{}, false, err
	}
	if cfg.LeaseDuration, err = durationEnv("PROVISIONING_LEASE_DURATION", cfg.LeaseDuration); err != nil {
		return Config{}, false, err
	}
	if cfg.RetryBase, err = durationEnv("PROVISIONING_RETRY_BASE", cfg.RetryBase); err != nil {
		return Config{}, false, err
	}
	if cfg.RetryMaximum, err = durationEnv("PROVISIONING_RETRY_MAXIMUM", cfg.RetryMaximum); err != nil {
		return Config{}, false, err
	}
	if raw := strings.TrimSpace(os.Getenv("PROVISIONING_BATCH_SIZE")); raw != "" {
		cfg.BatchSize, err = strconv.Atoi(raw)
		if err != nil {
			return Config{}, false, fmt.Errorf("parse PROVISIONING_BATCH_SIZE: %w", err)
		}
	}
	enabled := strings.EqualFold(strings.TrimSpace(os.Getenv("PROVISIONING_ENABLE_MOCK")), "true")
	if err := cfg.Validate(); err != nil {
		return Config{}, false, err
	}
	return cfg, enabled, nil
}
func durationEnv(key string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", key, err)
	}
	return v, nil
}
