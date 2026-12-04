package api

import (
	"context"
	_ "embed"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/dev-gopi/mycloud/internal/modules/iam"
	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/quotas"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
	"github.com/dev-gopi/mycloud/internal/platform/authn"
)

// openAPISpec is served by the API so the documentation contract travels with
// the binary that exposes it.
//
//go:embed openapi.yaml
var openAPISpec []byte

const swaggerUI = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>MyCloud API documentation</title><link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css"></head>
<body><div id="swagger-ui"></div><script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
<script>SwaggerUIBundle({url:'/openapi.yaml',dom_id:'#swagger-ui',persistAuthorization:true})</script></body></html>`

type readinessChecker interface {
	Ping(context.Context) error
}

type apiResponse struct {
	Status    string    `json:"status"`
	Service   string    `json:"service,omitempty"`
	Version   string    `json:"version,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

func NewRouter(
	logger *slog.Logger,
	db readinessChecker,
	version string,
	verifier authn.TokenVerifier,
	users identity.UserSynchronizer,
	tenancyService tenancy.Service,
	invitationService tenancy.InvitationApplication,
	membershipService tenancy.MembershipApplication,
	authorizer iam.Authorizer,
	quotaServices ...quotas.Application,
) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(30 * time.Second))

	r.Get("/openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(openAPISpec)
	})
	r.Get("/swagger", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "/swagger/", http.StatusPermanentRedirect)
	})
	r.Get("/swagger/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(swaggerUI))
	})

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, apiResponse{
			Status: "ok", Service: "mycloud-api", Timestamp: time.Now().UTC(),
		})
	})

	r.Get("/readyz", func(w http.ResponseWriter, req *http.Request) {
		ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			logger.WarnContext(req.Context(), "readiness_check_failed", slog.String("dependency", "postgresql"), slog.Any("error", err))
			writeJSON(w, http.StatusServiceUnavailable, apiResponse{
				Status: "not_ready", Service: "mycloud-api", Timestamp: time.Now().UTC(),
			})
			return
		}
		writeJSON(w, http.StatusOK, apiResponse{
			Status: "ready", Service: "mycloud-api", Timestamp: time.Now().UTC(),
		})
	})

	apiInfo := func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, apiResponse{
			Status: "scaffold", Service: "mycloud-api", Version: version, Timestamp: time.Now().UTC(),
		})
	}
	r.Get("/api/v1", apiInfo)
	r.Get("/api/v1/", apiInfo)

	if verifier != nil && users != nil {
		r.Route("/api/v1", func(api chi.Router) {
			api.Use(authn.Middleware(verifier))
			api.Use(synchronizeIdentityMiddleware(logger, users))

			api.Get("/me", func(w http.ResponseWriter, req *http.Request) {
				user, ok := identity.AuthenticatedUserFromContext(req.Context())
				if !ok {
					writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
					return
				}
				writeJSON(w, http.StatusOK, user)
			})

			if tenancyService != nil {
				handlers := tenancyHandlers{service: tenancyService}
				api.Post("/organizations", handlers.createOrganization)
				api.Get("/organizations", handlers.listOrganizations)
				api.With(requireOrganizationPermission(logger, authorizer, "organizations.read")).Get("/organizations/{organizationID}", handlers.getOrganization)
				api.With(requireOrganizationPermission(logger, authorizer, "projects.create")).Post("/organizations/{organizationID}/projects", handlers.createProject)
				api.With(requireOrganizationPermission(logger, authorizer, "projects.read")).Get("/organizations/{organizationID}/projects", handlers.listProjects)
				api.With(requireProjectPermission(logger, authorizer, "projects.read")).Get("/projects/{projectID}", handlers.getProject)
			}
			if invitationService != nil {
				handlers := invitationHandlers{service: invitationService}
				// Acceptance is authorized by possession of a valid invitation token
				// plus a verified authenticated identity; it is not an org-member action.
				api.Post("/invitations/accept", handlers.accept)
				api.With(requireOrganizationPermission(logger, authorizer, "organizations.members.manage")).Post("/organizations/{organizationID}/invitations", handlers.create)
				api.With(requireOrganizationPermission(logger, authorizer, "organizations.members.read")).Get("/organizations/{organizationID}/invitations", handlers.list)
				api.With(requireOrganizationPermission(logger, authorizer, "organizations.members.manage")).Delete("/organizations/{organizationID}/invitations/{invitationID}", handlers.revoke)
				api.With(requireOrganizationPermission(logger, authorizer, "organizations.members.manage")).Post("/organizations/{organizationID}/invitations/{invitationID}/resend", handlers.resend)
			}
			if membershipService != nil {
				handlers := membershipHandlers{service: membershipService}
				api.With(requireOrganizationPermission(logger, authorizer, "organizations.members.read")).Get("/organizations/{organizationID}/members", handlers.list)
				api.With(requireOrganizationPermission(logger, authorizer, "iam.role_bindings.manage")).Patch("/organizations/{organizationID}/members/{memberUserID}/role", handlers.changeRole)
				api.With(requireOrganizationPermission(logger, authorizer, "organizations.members.manage")).Post("/organizations/{organizationID}/members/{memberUserID}/suspend", handlers.suspend)
				api.With(requireOrganizationPermission(logger, authorizer, "organizations.members.manage")).Post("/organizations/{organizationID}/members/{memberUserID}/reactivate", handlers.reactivate)
				api.With(requireOrganizationPermission(logger, authorizer, "organizations.members.manage")).Delete("/organizations/{organizationID}/members/{memberUserID}", handlers.remove)
			}
			if len(quotaServices) > 0 && quotaServices[0] != nil {
				handlers := quotaHandlers{service: quotaServices[0]}
				api.With(requireOrganizationPermission(logger, authorizer, "quotas.read")).Get("/organizations/{organizationID}/quotas", handlers.listOrganization)
				api.With(requireOrganizationPermissionOrPermission(logger, authorizer, "usage.read", "quotas.manage")).Get("/organizations/{organizationID}/usage", handlers.listOrganizationUsage)
				api.With(requireOrganizationPermission(logger, authorizer, "quotas.manage")).Put("/organizations/{organizationID}/quotas/{resourceKey}", handlers.setOrganizationLimit)
				api.With(requireOrganizationPermission(logger, authorizer, "quotas.manage")).Put("/organizations/{organizationID}/projects/{projectID}/quotas/{resourceKey}", handlers.setProjectLimit)
				api.With(requireProjectOrOrganizationPermission(logger, authorizer, "quotas.read", "quotas.manage")).Get("/organizations/{organizationID}/projects/{projectID}/quotas", handlers.listProject)
				api.With(requireProjectOrOrganizationPermission(logger, authorizer, "usage.read", "quotas.manage")).Get("/organizations/{organizationID}/projects/{projectID}/usage", handlers.listProjectUsage)
			}
		})
	}

	return r
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
