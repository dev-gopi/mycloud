package api

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/your-org/mycloud/internal/modules/iam"
	"github.com/your-org/mycloud/internal/modules/identity"
	"github.com/your-org/mycloud/internal/modules/tenancy"
)

func requireOrganizationPermission(logger *slog.Logger, authorizer iam.Authorizer, action string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			organizationID := chi.URLParam(r, "organizationID")
			if !tenancy.IsUUID(organizationID) {
				writeError(w, http.StatusBadRequest, "invalid_organization_id", "organization_id must be a UUID")
				return
			}
			authorizeRequest(w, r, logger, authorizer, iam.AuthorizationRequest{
				SubjectUserID: authenticatedUserID(r),
				Action:        action,
				Scope: iam.Scope{
					Type:           iam.ScopeOrganization,
					OrganizationID: organizationID,
				},
			}, next)
		})
	}
}

func requireProjectPermission(logger *slog.Logger, authorizer iam.Authorizer, action string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			projectID := chi.URLParam(r, "projectID")
			if !tenancy.IsUUID(projectID) {
				writeError(w, http.StatusBadRequest, "invalid_project_id", "project_id must be a UUID")
				return
			}
			authorizeRequest(w, r, logger, authorizer, iam.AuthorizationRequest{
				SubjectUserID: authenticatedUserID(r),
				Action:        action,
				Scope: iam.Scope{
					Type:      iam.ScopeProject,
					ProjectID: projectID,
				},
			}, next)
		})
	}
}

func authenticatedUserID(r *http.Request) string {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		return ""
	}
	return user.ID
}

func authorizeRequest(w http.ResponseWriter, r *http.Request, logger *slog.Logger, authorizer iam.Authorizer, request iam.AuthorizationRequest, next http.Handler) {
	if request.SubjectUserID == "" {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	if authorizer == nil {
		writeError(w, http.StatusServiceUnavailable, "authorization_unavailable", "Authorization is not configured")
		return
	}
	decision, err := authorizer.Authorize(r.Context(), request)
	if err != nil {
		if logger != nil {
			logger.ErrorContext(r.Context(), "iam_authorization_failed", slog.String("action", request.Action), slog.String("scope_type", request.Scope.Type), slog.Any("error", err))
		}
		writeError(w, http.StatusServiceUnavailable, "authorization_unavailable", "Unable to evaluate authorization policy")
		return
	}
	if !decision.Allowed {
		writeError(w, http.StatusForbidden, "permission_denied", "You do not have permission to perform this operation")
		return
	}
	next.ServeHTTP(w, r)
}
