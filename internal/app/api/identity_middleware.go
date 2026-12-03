package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/platform/authn"
)

type identitySynchronizer interface {
	SyncAuthenticatedUser(ctx context.Context, profile identity.Profile) (identity.User, error)
}

func synchronizeIdentityMiddleware(logger *slog.Logger, users identitySynchronizer) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			principal, ok := authn.PrincipalFromContext(r.Context())
			if !ok {
				writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated principal is unavailable")
				return
			}

			user, err := users.SyncAuthenticatedUser(r.Context(), identity.Profile{
				Issuer:            principal.Issuer,
				Subject:           principal.Subject,
				Email:             principal.Email,
				EmailVerified:     principal.EmailVerified,
				DisplayName:       principal.DisplayName,
				PreferredUsername: principal.PreferredUsername,
			})
			if errors.Is(err, identity.ErrUserNotActive) {
				writeError(w, http.StatusForbidden, "user_not_active", "The local MyCloud account is not active")
				return
			}
			if err != nil {
				logger.ErrorContext(r.Context(), "identity_synchronization_failed", slog.Any("error", err))
				writeError(w, http.StatusInternalServerError, "identity_synchronization_failed", "Unable to synchronize authenticated identity")
				return
			}

			ctx := identity.WithAuthenticatedUser(r.Context(), user)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
