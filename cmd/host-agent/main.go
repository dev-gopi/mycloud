package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/dev-gopi/mycloud/internal/hostagent"
	"github.com/dev-gopi/mycloud/internal/platform/logging"
)

var version = "dev"

func main() {
	logger := logging.New(os.Stdout)
	cfg, err := hostagent.LoadConfig()
	if err != nil {
		logger.Error("host_agent_configuration_error", slog.Any("error", err))
		os.Exit(1)
	}
	journal, err := hostagent.NewJournal(cfg.StateDir)
	if err != nil {
		logger.Error("host_agent_journal_initialization_failed", slog.Any("error", err))
		os.Exit(1)
	}
	driver, err := hostagent.NewLibvirtDriver(cfg, nil)
	if err != nil {
		logger.Error("host_agent_libvirt_initialization_failed", slog.Any("error", err))
		os.Exit(1)
	}
	handler, err := hostagent.NewHTTPHandler(cfg, driver, journal, logger)
	if err != nil {
		logger.Error("host_agent_handler_initialization_failed", slog.Any("error", err))
		os.Exit(1)
	}
	server, err := hostagent.NewServer(cfg, handler)
	if err != nil {
		logger.Error("host_agent_server_initialization_failed", slog.Any("error", err))
		os.Exit(1)
	}
	reporter, err := hostagent.NewReporter(cfg, logger)
	if err != nil {
		logger.Error("host_agent_reporter_initialization_failed", slog.Any("error", err))
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger.Info("host_agent_started", slog.String("version", version), slog.String("region", cfg.Region), slog.String("listen_addr", cfg.ListenAddr), slog.Int("max_concurrency", cfg.MaxConcurrency), slog.Bool("heartbeat_enabled", reporter != nil))
	if reporter != nil {
		go reporter.Run(ctx)
	}
	if err := server.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("host_agent_stopped_with_error", slog.Any("error", err))
		os.Exit(1)
	}
	logger.Info("host_agent_stopped")
}
