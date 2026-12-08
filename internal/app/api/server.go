package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/dev-gopi/mycloud/internal/modules/audit"
	"github.com/dev-gopi/mycloud/internal/modules/compute"
	"github.com/dev-gopi/mycloud/internal/modules/iam"
	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/images"
	"github.com/dev-gopi/mycloud/internal/modules/inventory"
	"github.com/dev-gopi/mycloud/internal/modules/metering"
	"github.com/dev-gopi/mycloud/internal/modules/quotas"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
	"github.com/dev-gopi/mycloud/internal/platform/authn"
	"github.com/dev-gopi/mycloud/internal/platform/config"
	"github.com/dev-gopi/mycloud/internal/platform/database"
	"github.com/dev-gopi/mycloud/internal/platform/ratelimit"
	"github.com/dev-gopi/mycloud/internal/platform/secretbox"
)

func Run(ctx context.Context, cfg config.Config, logger *slog.Logger, version string) error {
	pool, err := database.Open(ctx, database.Config{
		URL:      cfg.DatabaseURL,
		MaxConns: cfg.DBMaxConns,
	})
	if err != nil {
		return err
	}
	defer pool.Close()

	verifier, err := authn.NewVerifier(ctx, authn.Config{
		IssuerURL:        cfg.OIDCIssuerURL,
		Audience:         cfg.OIDCAudience,
		AllowedClientIDs: cfg.OIDCAllowedClientIDs,
		AllowHTTP:        cfg.AppEnv == "development",
	})
	if err != nil {
		return fmt.Errorf("initialize OIDC verifier: %w", err)
	}
	logger.Info("oidc_verifier_initialized", slog.String("issuer", cfg.OIDCIssuerURL), slog.String("audience", cfg.OIDCAudience))

	userRepository := identity.NewRepository(pool)
	tenancyRepository := tenancy.NewRepository(pool)
	invitationCipher, err := secretbox.NewAESGCM(cfg.InvitationEncryptionKey, cfg.InvitationEncryptionKeyID)
	if err != nil {
		return fmt.Errorf("initialize invitation token encryption: %w", err)
	}
	invitationLimiter := ratelimit.NewPostgres(pool)
	invitationService := tenancy.NewInvitationService(tenancyRepository, invitationLimiter, invitationCipher)
	membershipLimiter := ratelimit.NewPostgres(pool)
	membershipService := tenancy.NewMembershipService(tenancyRepository, membershipLimiter)
	projectMembershipLimiter := ratelimit.NewPostgres(pool)
	projectMembershipService := tenancy.NewProjectMembershipService(tenancyRepository, projectMembershipLimiter)
	authorizationRepository := iam.NewRepository(pool)
	quotaRepository := quotas.NewRepository(pool)
	quotaService := quotas.NewService(quotaRepository)
	meteringRepository := metering.NewRepository(pool)
	meteringService := metering.NewService(meteringRepository)
	inventoryRepository := inventory.NewRepository(pool)
	inventoryService := inventory.NewService(inventoryRepository, quotaService)
	computeRepository := compute.NewRepository(pool)
	computeService := compute.NewService(computeRepository)
	auditRepository := audit.NewRepository(pool)
	imageStore, err := images.NewFileStore(cfg.ImageStoreDir)
	if err != nil {
		return fmt.Errorf("initialize image store: %w", err)
	}
	imageRepository := images.NewRepository(pool)
	imageService := images.NewService(imageRepository, imageStore)
	server := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: NewRouter(RouterDeps{
			Logger:                   logger,
			DB:                       pool,
			Version:                  version,
			Verifier:                 verifier,
			Users:                    userRepository,
			TenancyService:           tenancyRepository,
			InvitationService:        invitationService,
			MembershipService:        membershipService,
			Authorizer:               authorizationRepository,
			QuotaService:             quotaService,
			MeteringService:          meteringService,
			InventoryService:         inventoryService,
			ComputeService:           computeService,
			ProjectMembershipService: projectMembershipService,
			AuditService:             auditRepository,
			ImageService:             imageService,
		}),
		ReadHeaderTimeout: cfg.HTTPReadTimeout,
		ReadTimeout:       cfg.HTTPReadTimeout,
		WriteTimeout:      cfg.HTTPWriteTimeout,
		IdleTimeout:       cfg.HTTPIdleTimeout,
		MaxHeaderBytes:    1 << 20,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("http_server_listening", slog.String("address", cfg.HTTPAddr), slog.String("environment", cfg.AppEnv))
		errCh <- server.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("HTTP server: %w", err)
		}
		return nil
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			return fmt.Errorf("graceful HTTP shutdown: %w", err)
		}
		logger.Info("http_server_shutdown_complete")
		return nil
	}
}
