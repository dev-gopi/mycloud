package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/your-org/mycloud/internal/app/api"
	"github.com/your-org/mycloud/internal/platform/config"
	"github.com/your-org/mycloud/internal/platform/logging"
)

var version = "dev"

func main() {
	logger := logging.New(os.Stdout)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("configuration_error", slog.String("error", err.Error()))
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Info("starting_service", slog.String("service", "mycloud-api"), slog.String("version", version))
	if err := api.Run(ctx, cfg, logger, version); err != nil {
		logger.Error("service_stopped_with_error", slog.String("error", err.Error()))
		os.Exit(1)
	}
}
