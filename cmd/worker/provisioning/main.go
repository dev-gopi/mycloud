package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/dev-gopi/mycloud/internal/modules/provisioning"
	"github.com/dev-gopi/mycloud/internal/platform/config"
	"github.com/dev-gopi/mycloud/internal/platform/database"
	"github.com/dev-gopi/mycloud/internal/platform/logging"
)

var version = "dev"

func main() {
	logger := logging.New(os.Stdout)
	appConfig, err := config.LoadForProvisioningWorker()
	if err != nil {
		logger.Error("provisioning_configuration_error", slog.Any("error", err))
		os.Exit(1)
	}
	workerConfig, enableMock, err := provisioning.LoadConfig()
	if err != nil {
		logger.Error("provisioning_worker_configuration_error", slog.Any("error", err))
		os.Exit(1)
	}
	if enableMock && appConfig.AppEnv != "development" {
		logger.Error("mock_provider_forbidden_outside_development")
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := database.Open(ctx, database.Config{URL: appConfig.DatabaseURL, MaxConns: 4})
	if err != nil {
		logger.Error("provisioning_database_startup_failed", slog.Any("error", err))
		os.Exit(1)
	}
	defer pool.Close()
	registry := provisioning.NewRegistry()
	if enableMock {
		if err := registry.Register("mock", provisioning.MockProvider{}); err != nil {
			logger.Error("provisioning_provider_registration_failed", slog.Any("error", err))
			os.Exit(1)
		}
	}
	if registry.Len() == 0 {
		logger.Error("no_provisioning_provider_adapters_registered", slog.String("hint", "register a real provider adapter or enable the development-only mock adapter"))
		os.Exit(1)
	}
	worker, err := provisioning.NewWorker(provisioning.NewPostgresStore(pool), registry, logger, workerConfig)
	if err != nil {
		logger.Error("provisioning_worker_initialization_failed", slog.Any("error", err))
		os.Exit(1)
	}
	logger.Info("provisioning_worker_started", slog.String("version", version), slog.String("worker_id", workerConfig.WorkerID), slog.Bool("mock_provider_enabled", enableMock))
	if err := worker.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("provisioning_worker_stopped_with_error", slog.Any("error", err))
		os.Exit(1)
	}
	logger.Info("provisioning_worker_stopped")
}
