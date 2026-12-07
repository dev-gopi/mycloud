package api

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/dev-gopi/mycloud/internal/modules/iam"
	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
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
			organizationID := chi.URLParam(r, "organizationID")
			if organizationID != "" && !tenancy.IsUUID(organizationID) {
				writeError(w, http.StatusBadRequest, "invalid_organization_id", "organization_id must be a UUID")
				return
			}
			resourceARN := ""
			if tenancy.IsUUID(organizationID) {
				resourceARN = "mycloud:organization:" + organizationID + ":project:" + projectID
				if resourceID := chi.URLParam(r, "resourceID"); tenancy.IsUUID(resourceID) {
					resourceARN += ":resource:" + resourceID
				}
			}
			authorizeRequest(w, r, logger, authorizer, iam.AuthorizationRequest{
				SubjectUserID: authenticatedUserID(r),
				Action:        action,
				Scope: iam.Scope{
					Type:           iam.ScopeProject,
					OrganizationID: organizationID,
					ProjectID:      projectID,
					ResourceARN:    resourceARN,
				},
			}, next)
		})
	}
}

// requireOrganizationPermissionOrPermission accepts either of two
// organization-scoped permissions without changing the database RLS boundary.
func requireOrganizationPermissionOrPermission(
	logger *slog.Logger,
	authorizer iam.Authorizer,
	primaryAction string,
	fallbackAction string,
) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			organizationID := chi.URLParam(r, "organizationID")
			if !tenancy.IsUUID(organizationID) {
				writeError(w, http.StatusBadRequest, "invalid_organization_id", "organization_id must be a UUID")
				return
			}
			userID := authenticatedUserID(r)
			if userID == "" {
				writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
				return
			}
			if authorizer == nil {
				writeError(w, http.StatusServiceUnavailable, "authorization_unavailable", "Authorization is not configured")
				return
			}
			for _, action := range []string{primaryAction, fallbackAction} {
				request := iam.AuthorizationRequest{
					SubjectUserID: userID,
					Action:        action,
					Scope:         iam.Scope{Type: iam.ScopeOrganization, OrganizationID: organizationID},
				}
				decision, err := authorizer.Authorize(r.Context(), request)
				if err != nil {
					if logger != nil {
						logger.ErrorContext(r.Context(), "iam_authorization_failed",
							slog.String("action", request.Action),
							slog.String("scope_type", request.Scope.Type),
							slog.Any("error", err),
						)
					}
					writeError(w, http.StatusServiceUnavailable, "authorization_unavailable", "Unable to evaluate authorization policy")
					return
				}
				if decision.Reason == "explicit_policy_deny" {
					writeError(w, http.StatusForbidden, "permission_denied", "An IAM policy explicitly denies this operation")
					return
				}
				if decision.Allowed {
					next.ServeHTTP(w, r)
					return
				}
			}
			writeError(w, http.StatusForbidden, "permission_denied", "You do not have permission to perform this operation")
		})
	}
}

// requireProjectOrOrganizationPermission accepts either a project-scoped
// permission or an organization-scoped administrative permission. Database
// RLS remains the final data boundary, so the fallback does not broaden the
// rows a caller can read beyond the matching database policy.
func requireProjectOrOrganizationPermission(
	logger *slog.Logger,
	authorizer iam.Authorizer,
	projectAction string,
	organizationAction string,
) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			organizationID := chi.URLParam(r, "organizationID")
			projectID := chi.URLParam(r, "projectID")
			if !tenancy.IsUUID(organizationID) {
				writeError(w, http.StatusBadRequest, "invalid_organization_id", "organization_id must be a UUID")
				return
			}
			if !tenancy.IsUUID(projectID) {
				writeError(w, http.StatusBadRequest, "invalid_project_id", "project_id must be a UUID")
				return
			}
			userID := authenticatedUserID(r)
			if userID == "" {
				writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
				return
			}
			if authorizer == nil {
				writeError(w, http.StatusServiceUnavailable, "authorization_unavailable", "Authorization is not configured")
				return
			}

			resourceARN := "mycloud:organization:" + organizationID + ":project:" + projectID
			if resourceID := chi.URLParam(r, "resourceID"); tenancy.IsUUID(resourceID) {
				resourceARN += ":resource:" + resourceID
			}
			checks := []iam.AuthorizationRequest{
				{
					SubjectUserID: userID,
					Action:        projectAction,
					Scope: iam.Scope{
						Type: iam.ScopeProject, OrganizationID: organizationID, ProjectID: projectID, ResourceARN: resourceARN,
					},
				},
				{
					SubjectUserID: userID,
					Action:        organizationAction,
					Scope: iam.Scope{
						Type: iam.ScopeOrganization, OrganizationID: organizationID,
					},
				},
			}
			for _, check := range checks {
				decision, err := authorizer.Authorize(r.Context(), check)
				if err != nil {
					if logger != nil {
						logger.ErrorContext(r.Context(), "iam_authorization_failed",
							slog.String("action", check.Action),
							slog.String("scope_type", check.Scope.Type),
							slog.Any("error", err),
						)
					}
					writeError(w, http.StatusServiceUnavailable, "authorization_unavailable", "Unable to evaluate authorization policy")
					return
				}
				// An explicit Deny always wins, even if a faulty/misconfigured
				// authorizer accidentally marks the same decision as allowed.
				if decision.Reason == "explicit_policy_deny" {
					writeError(w, http.StatusForbidden, "permission_denied", "An IAM policy explicitly denies this operation")
					return
				}
				if decision.Allowed {
					next.ServeHTTP(w, r)
					return
				}
			}
			writeError(w, http.StatusForbidden, "permission_denied", "You do not have permission to perform this operation")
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
	if decision.Reason == "explicit_policy_deny" || !decision.Allowed {
		writeError(w, http.StatusForbidden, "permission_denied", "You do not have permission to perform this operation")
		return
	}
	next.ServeHTTP(w, r)
}
