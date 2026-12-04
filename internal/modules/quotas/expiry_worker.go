package quotas

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultExpiryPollInterval = 15 * time.Second
	DefaultExpiryBatchSize    = 250
	MinExpiryPollInterval     = time.Second
	MaxExpiryPollInterval     = time.Hour
	MaxExpiryBatchSize        = 1000
)

// ExpiryStore is the narrow operation required by the quota expiry worker.
type ExpiryStore interface {
	ExpireDueReservations(context.Context, int) (int, error)
}

// ExpiryWorkerConfig bounds the amount of reservation maintenance done per
// database call and controls how frequently the worker polls.
type ExpiryWorkerConfig struct {
	PollInterval time.Duration
	BatchSize    int
}

// LoadExpiryWorkerConfig reads worker settings from the process environment.
// Defaults are conservative and safe for a single-node development install.
func LoadExpiryWorkerConfig() (ExpiryWorkerConfig, error) {
	cfg := ExpiryWorkerConfig{
		PollInterval: DefaultExpiryPollInterval,
		BatchSize:    DefaultExpiryBatchSize,
	}

	if raw := strings.TrimSpace(os.Getenv("QUOTA_EXPIRY_POLL_INTERVAL")); raw != "" {
		value, err := time.ParseDuration(raw)
		if err != nil {
			return ExpiryWorkerConfig{}, fmt.Errorf("parse QUOTA_EXPIRY_POLL_INTERVAL: %w", err)
		}
		cfg.PollInterval = value
	}
	if raw := strings.TrimSpace(os.Getenv("QUOTA_EXPIRY_BATCH_SIZE")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil {
			return ExpiryWorkerConfig{}, fmt.Errorf("parse QUOTA_EXPIRY_BATCH_SIZE: %w", err)
		}
		cfg.BatchSize = value
	}
	if err := cfg.Validate(); err != nil {
		return ExpiryWorkerConfig{}, err
	}
	return cfg, nil
}

func (c ExpiryWorkerConfig) Validate() error {
	if c.PollInterval < MinExpiryPollInterval || c.PollInterval > MaxExpiryPollInterval {
		return fmt.Errorf("quota expiry poll interval must be between %s and %s", MinExpiryPollInterval, MaxExpiryPollInterval)
	}
	if c.BatchSize < 1 || c.BatchSize > MaxExpiryBatchSize {
		return fmt.Errorf("quota expiry batch size must be between 1 and %d", MaxExpiryBatchSize)
	}
	return nil
}

// ExpiryWorker periodically expires due reservations. Database errors are
// logged and retried on the next tick; shutdown is controlled by context.
type ExpiryWorker struct {
	store  ExpiryStore
	logger *slog.Logger
	config ExpiryWorkerConfig
}

func NewExpiryWorker(store ExpiryStore, logger *slog.Logger, config ExpiryWorkerConfig) (*ExpiryWorker, error) {
	if store == nil {
		return nil, errors.New("quota expiry store is required")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &ExpiryWorker{store: store, logger: logger, config: config}, nil
}

// RunOnce executes one bounded sweep. It is exported for deterministic
// operational checks and tests; the normal process uses Run.
func (w *ExpiryWorker) RunOnce(ctx context.Context) (int, error) {
	if w == nil || w.store == nil {
		return 0, errors.New("quota expiry worker is not configured")
	}
	if ctx == nil {
		return 0, errors.New("quota expiry worker context is required")
	}
	expired, err := w.store.ExpireDueReservations(ctx, w.config.BatchSize)
	if err != nil {
		return 0, err
	}
	if expired < 0 || expired > w.config.BatchSize {
		return 0, fmt.Errorf("quota expiry store returned %d rows for batch size %d", expired, w.config.BatchSize)
	}
	return expired, nil
}

func (w *ExpiryWorker) Run(ctx context.Context) error {
	if w == nil || w.store == nil {
		return errors.New("quota expiry worker is not configured")
	}
	if ctx == nil {
		return errors.New("quota expiry worker context is required")
	}

	ticker := time.NewTicker(w.config.PollInterval)
	defer ticker.Stop()

	w.runAndLog(ctx)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			w.runAndLog(ctx)
		}
	}
}

func (w *ExpiryWorker) runAndLog(ctx context.Context) {
	started := time.Now()
	expired, err := w.RunOnce(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		w.logger.ErrorContext(ctx, "quota_reservation_expiry_sweep_failed", slog.Any("error", err))
		return
	}

	w.logger.InfoContext(ctx, "quota_reservation_expiry_sweep_completed",
		slog.Int("expired_reservations", expired),
		slog.Int("batch_size", w.config.BatchSize),
		slog.Duration("duration", time.Since(started)),
	)
	if expired == w.config.BatchSize {
		w.logger.WarnContext(ctx, "quota_reservation_expiry_batch_full",
			slog.Int("batch_size", w.config.BatchSize),
			slog.String("note", "more due reservations may remain until the next poll"),
		)
	}
}
