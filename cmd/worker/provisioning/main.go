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
	libvirtConfig, err := provisioning.LoadLibvirtAgentConfig()
	if err != nil {
		logger.Error("libvirt_provider_configuration_error", slog.Any("error", err))
		os.Exit(1)
	}
	if libvirtConfig.Enabled {
		libvirtProvider, err := provisioning.NewLibvirtProvider(libvirtConfig)
		if err != nil {
			logger.Error("libvirt_provider_initialization_failed", slog.Any("error", err))
			os.Exit(1)
		}
		if err := registry.Register("libvirt", libvirtProvider); err != nil {
			logger.Error("provisioning_provider_registration_failed", slog.Any("error", err))
			os.Exit(1)
		}
	}
	if registry.Len() == 0 {
		logger.Error("no_provisioning_provider_adapters_registered", slog.String("hint", "register a real provider adapter or enable the development-only mock adapter"))
		os.Exit(1)
	}
	var workerStore provisioning.Store = provisioning.NewPostgresStore(pool)
	if !libvirtConfig.DynamicPlacement {
		// Embedding only the Store interface deliberately hides ResolvePlacement,
		// preserving Phase 2.0 single-agent behavior until scheduling is enabled.
		workerStore = storeWithoutPlacement{Store: workerStore}
	}
	worker, err := provisioning.NewWorker(workerStore, registry, logger, workerConfig)
	if err != nil {
		logger.Error("provisioning_worker_initialization_failed", slog.Any("error", err))
		os.Exit(1)
	}
	logger.Info("provisioning_worker_started", slog.String("version", version), slog.String("worker_id", workerConfig.WorkerID), slog.Bool("mock_provider_enabled", enableMock), slog.Bool("libvirt_provider_enabled", libvirtConfig.Enabled), slog.Bool("libvirt_dynamic_placement_enabled", libvirtConfig.DynamicPlacement))
	if err := worker.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("provisioning_worker_stopped_with_error", slog.Any("error", err))
		os.Exit(1)
	}
	logger.Info("provisioning_worker_stopped")
}

// storeWithoutPlacement hides the optional PlacementResolver extension while
// forwarding the durable provisioning Store contract unchanged.
type storeWithoutPlacement struct {
	provisioning.Store
}
