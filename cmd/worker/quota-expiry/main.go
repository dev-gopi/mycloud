package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/dev-gopi/mycloud/internal/modules/quotas"
	"github.com/dev-gopi/mycloud/internal/platform/config"
	"github.com/dev-gopi/mycloud/internal/platform/database"
	"github.com/dev-gopi/mycloud/internal/platform/logging"
)

var version = "dev"

func main() {
	logger := logging.New(os.Stdout)
	appConfig, err := config.LoadForQuotaWorker()
	if err != nil {
		logger.Error("quota_expiry_configuration_error", slog.Any("error", err))
		os.Exit(1)
	}
	workerConfig, err := quotas.LoadExpiryWorkerConfig()
	if err != nil {
		logger.Error("quota_expiry_worker_configuration_error", slog.Any("error", err))
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := database.Open(ctx, database.Config{
		URL:      appConfig.DatabaseURL,
		MaxConns: 2,
	})
	if err != nil {
		logger.Error("quota_expiry_database_startup_failed", slog.Any("error", err))
		os.Exit(1)
	}
	defer pool.Close()

	repository := quotas.NewRepository(pool)
	worker, err := quotas.NewExpiryWorker(repository, logger, workerConfig)
	if err != nil {
		logger.Error("quota_expiry_worker_initialization_failed", slog.Any("error", err))
		os.Exit(1)
	}

	logger.Info("quota_expiry_worker_started",
		slog.String("version", version),
		slog.Duration("poll_interval", workerConfig.PollInterval),
		slog.Int("batch_size", workerConfig.BatchSize),
	)
	if err := worker.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("quota_expiry_worker_stopped_with_error", slog.Any("error", err))
		os.Exit(1)
	}
	logger.Info("quota_expiry_worker_stopped")
}
