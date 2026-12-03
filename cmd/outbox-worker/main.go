package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/dev-gopi/mycloud/internal/modules/notifications/outbox"
	"github.com/dev-gopi/mycloud/internal/platform/config"
	"github.com/dev-gopi/mycloud/internal/platform/database"
	"github.com/dev-gopi/mycloud/internal/platform/logging"
	"github.com/dev-gopi/mycloud/internal/platform/secretbox"
)

var version = "dev"

func main() {
	logger := logging.New(os.Stdout)
	appConfig, err := config.LoadForWorker()
	if err != nil {
		logger.Error("configuration_error", slog.Any("error", err))
		os.Exit(1)
	}
	runtimeConfig, err := outbox.LoadRuntimeConfig(appConfig.AppEnv)
	if err != nil {
		logger.Error("outbox_configuration_error", slog.Any("error", err))
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := database.Open(ctx, database.Config{URL: appConfig.DatabaseURL, MaxConns: appConfig.DBMaxConns})
	if err != nil {
		logger.Error("database_startup_failed", slog.Any("error", err))
		os.Exit(1)
	}
	defer pool.Close()

	cipher, err := secretbox.NewAESGCM(appConfig.InvitationEncryptionKey, appConfig.InvitationEncryptionKeyID)
	if err != nil {
		logger.Error("invitation_cipher_initialization_failed", slog.Any("error", err))
		os.Exit(1)
	}
	mailer, err := outbox.NewSMTPMailer(runtimeConfig.SMTP)
	if err != nil {
		logger.Error("smtp_configuration_invalid", slog.Any("error", err))
		os.Exit(1)
	}
	worker, err := outbox.NewWorker(
		outbox.NewPostgresStore(pool), cipher, mailer, logger, runtimeConfig.Worker,
	)
	if err != nil {
		logger.Error("outbox_worker_initialization_failed", slog.Any("error", err))
		os.Exit(1)
	}
	logger.Info("outbox_worker_started", slog.String("worker_id", runtimeConfig.Worker.WorkerID), slog.String("version", version))
	if err := worker.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("outbox_worker_stopped_with_error", slog.Any("error", err))
		os.Exit(1)
	}
	logger.Info("outbox_worker_stopped")
}
