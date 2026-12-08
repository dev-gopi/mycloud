package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	apiopenapi "github.com/dev-gopi/mycloud/api/openapi"
	"github.com/dev-gopi/mycloud/internal/app/console"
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
)

type readinessChecker interface {
	Ping(context.Context) error
}

type apiResponse struct {
	Status    string    `json:"status"`
	Service   string    `json:"service,omitempty"`
	Version   string    `json:"version,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// RouterDeps groups the dependencies wired into the HTTP API router.
type RouterDeps struct {
	Logger                   *slog.Logger
	DB                       readinessChecker
	Version                  string
	Verifier                 authn.TokenVerifier
	Users                    identity.UserSynchronizer
	TenancyService           tenancy.Service
	InvitationService        tenancy.InvitationApplication
	MembershipService        tenancy.MembershipApplication
	Authorizer               iam.Authorizer
	QuotaService             quotas.Application
	MeteringService          metering.Application
	InventoryService         inventory.Application
	ComputeService           compute.Application
	ProjectMembershipService tenancy.ProjectMembershipApplication
	AuditService             audit.Application
	ImageService             images.Application
}

// NewRouter constructs the HTTP handler for the control-plane API and embedded console.
func NewRouter(deps RouterDeps) http.Handler {
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	db := deps.DB
	version := deps.Version
	verifier := deps.Verifier
	users := deps.Users
	tenancyService := deps.TenancyService
	invitationService := deps.InvitationService
	membershipService := deps.MembershipService
	authorizer := deps.Authorizer
	quotaService := deps.QuotaService
	meteringService := deps.MeteringService
	inventoryService := deps.InventoryService
	computeService := deps.ComputeService
	projectMembershipService := deps.ProjectMembershipService
	auditService := deps.AuditService
	imageService := deps.ImageService
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(30 * time.Second))

	// The browser console is embedded into the API binary so a single local
	// origin serves the dashboard, OIDC callback and REST API.
	r.Get("/", console.IndexHandler())
	r.Get("/auth/callback", console.IndexHandler())
	r.Get("/invitations/accept", console.IndexHandler())
	r.Get("/console-config.json", console.ConfigHandler())
	r.Handle("/assets/*", console.AssetsHandler())

	r.Get("/openapi.yaml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(apiopenapi.Spec)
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
			Status: "ok", Service: "mycloud-api", Version: version, Timestamp: time.Now().UTC(),
		})
	}
	r.Get("/api/v1", apiInfo)
	r.Get("/api/v1/", apiInfo)

	if computeService != nil {
		internalHandlers := computeInternalHandlers{service: computeService}
		r.Post("/api/v1/internal/compute/hosts/{hostID}/heartbeat", internalHandlers.heartbeat)
	}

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
			if projectMembershipService != nil {
				handlers := projectMembershipHandlers{service: projectMembershipService}
				api.With(requireProjectOrOrganizationPermission(logger, authorizer, "projects.members.manage", "organizations.members.manage")).Get("/organizations/{organizationID}/projects/{projectID}/members", handlers.list)
				api.With(requireProjectOrOrganizationPermission(logger, authorizer, "projects.members.manage", "organizations.members.manage")).With(requireProjectOrOrganizationPermission(logger, authorizer, "iam.role_bindings.manage", "iam.role_bindings.manage")).Post("/organizations/{organizationID}/projects/{projectID}/members", handlers.add)
				api.With(requireProjectOrOrganizationPermission(logger, authorizer, "iam.role_bindings.manage", "iam.role_bindings.manage")).Patch("/organizations/{organizationID}/projects/{projectID}/members/{memberUserID}/role", handlers.changeRole)
				api.With(requireProjectOrOrganizationPermission(logger, authorizer, "projects.members.manage", "organizations.members.manage")).Post("/organizations/{organizationID}/projects/{projectID}/members/{memberUserID}/suspend", handlers.suspend)
				api.With(requireProjectOrOrganizationPermission(logger, authorizer, "projects.members.manage", "organizations.members.manage")).Post("/organizations/{organizationID}/projects/{projectID}/members/{memberUserID}/reactivate", handlers.reactivate)
				api.With(requireProjectOrOrganizationPermission(logger, authorizer, "projects.members.manage", "organizations.members.manage")).With(requireProjectOrOrganizationPermission(logger, authorizer, "iam.role_bindings.manage", "iam.role_bindings.manage")).Delete("/organizations/{organizationID}/projects/{projectID}/members/{memberUserID}", handlers.remove)
			}
			if auditService != nil {
				handlers := auditHandlers{service: auditService}
				api.With(requireOrganizationPermission(logger, authorizer, "audit.events.read")).Get("/organizations/{organizationID}/audit-events", handlers.list)
			}
			if policyService, ok := authorizer.(iam.PolicyApplication); ok && policyService != nil {
				handlers := policyHandlers{service: policyService}
				handlers.authorizer = authorizer
				base := "/organizations/{organizationID}/iam/policies"
				api.With(requireOrganizationPermission(logger, authorizer, "iam.policies.read")).Get(base, handlers.list)
				api.With(requireOrganizationPermission(logger, authorizer, "iam.policies.read")).Get(base+"/catalog", handlers.catalog)
				api.With(requireOrganizationPermission(logger, authorizer, "iam.policies.manage")).Post(base, handlers.create)
				api.With(requireOrganizationPermission(logger, authorizer, "iam.policies.manage")).Patch(base+"/{policyID}", handlers.update)
				api.With(requireOrganizationPermission(logger, authorizer, "iam.policies.manage")).Delete(base+"/{policyID}", handlers.delete)
				api.With(requireOrganizationPermission(logger, authorizer, "iam.policies.read")).Get(base+"/{policyID}/bindings", handlers.listBindings)
				api.With(requireOrganizationPermission(logger, authorizer, "iam.policies.manage")).Post(base+"/{policyID}/bindings", handlers.attach)
				api.With(requireOrganizationPermission(logger, authorizer, "iam.policies.manage")).Delete(base+"/bindings/{bindingID}", handlers.detach)
			}
			if authorizer != nil {
				evaluator := policyHandlers{authorizer: authorizer}
				api.With(requireOrganizationPermission(logger, authorizer, "iam.policies.read")).Post("/organizations/{organizationID}/iam/evaluate", evaluator.evaluate)
				api.With(requireOrganizationPermission(logger, authorizer, "iam.policies.read")).Post("/organizations/{organizationID}/iam/compare", evaluator.compare)
			}
			if quotaService != nil {
				handlers := quotaHandlers{service: quotaService}
				api.With(requireOrganizationPermission(logger, authorizer, "quotas.read")).Get("/organizations/{organizationID}/quotas", handlers.listOrganization)
				api.With(requireOrganizationPermissionOrPermission(logger, authorizer, "usage.read", "quotas.manage")).Get("/organizations/{organizationID}/usage", handlers.listOrganizationUsage)
				api.With(requireOrganizationPermission(logger, authorizer, "quotas.manage")).Put("/organizations/{organizationID}/quotas/{resourceKey}", handlers.setOrganizationLimit)
				api.With(requireOrganizationPermission(logger, authorizer, "quotas.manage")).Put("/organizations/{organizationID}/projects/{projectID}/quotas/{resourceKey}", handlers.setProjectLimit)
				api.With(requireProjectOrOrganizationPermission(logger, authorizer, "quotas.read", "quotas.manage")).Get("/organizations/{organizationID}/projects/{projectID}/quotas", handlers.listProject)
				api.With(requireProjectOrOrganizationPermission(logger, authorizer, "usage.read", "quotas.manage")).Get("/organizations/{organizationID}/projects/{projectID}/usage", handlers.listProjectUsage)
			}
			if meteringService != nil {
				handlers := meteringHandlers{service: meteringService}
				api.With(requireProjectPermission(logger, authorizer, "usage.ingest")).Post("/organizations/{organizationID}/projects/{projectID}/usage-events", handlers.ingest)
				api.With(requireProjectPermission(logger, authorizer, "usage.read")).Get("/organizations/{organizationID}/projects/{projectID}/metering/hourly", handlers.hourly)
				api.With(requireProjectPermission(logger, authorizer, "usage.read")).Get("/organizations/{organizationID}/projects/{projectID}/usage/reconciliation", handlers.reconcileProject)
			}
			if inventoryService != nil {
				handlers := inventoryHandlers{service: inventoryService}
				base := "/organizations/{organizationID}/projects/{projectID}/resources"
				api.With(requireProjectPermission(logger, authorizer, "inventory.resources.create")).Post(base, handlers.create)
				api.With(requireProjectPermission(logger, authorizer, "inventory.resources.read")).Get(base, handlers.list)
				api.With(requireProjectPermission(logger, authorizer, "inventory.resources.read")).Get(base+"/{resourceID}", handlers.get)
				api.With(requireProjectPermission(logger, authorizer, "inventory.resources.manage")).Post(base+"/{resourceID}/transitions", handlers.transition)
				api.With(requireProjectPermission(logger, authorizer, "inventory.resources.read")).Get(base+"/{resourceID}/events", handlers.events)

				if operationService, ok := inventoryService.(inventory.OperationApplication); ok {
					operationHandlers := operationHandlers{service: operationService}
					operationsBase := "/organizations/{organizationID}/projects/{projectID}/operations"
					api.With(requireProjectPermission(logger, authorizer, "inventory.resources.read")).Get(operationsBase, operationHandlers.list)
					api.With(requireProjectPermission(logger, authorizer, "inventory.resources.read")).Get(operationsBase+"/{operationID}", operationHandlers.get)
					api.With(requireProjectPermission(logger, authorizer, "inventory.resources.read")).Get(operationsBase+"/{operationID}/attempts", operationHandlers.attempts)
					api.With(requireProjectPermission(logger, authorizer, "inventory.resources.manage")).Post(operationsBase+"/{operationID}/retry", operationHandlers.retry)
				}
			}
			if computeService != nil {
				handlers := computeHandlers{service: computeService}
				base := "/organizations/{organizationID}/compute/hosts"
				api.With(requireOrganizationPermission(logger, authorizer, "compute.hosts.manage")).Post(base, handlers.register)
				api.With(requireOrganizationPermission(logger, authorizer, "compute.hosts.read")).Get(base, handlers.list)
				api.With(requireOrganizationPermission(logger, authorizer, "compute.hosts.read")).Get(base+"/{hostID}", handlers.get)
				api.With(requireOrganizationPermission(logger, authorizer, "compute.hosts.manage")).Patch(base+"/{hostID}/status", handlers.setStatus)
			}
			if imageService != nil {
				handlers := imageHandlers{service: imageService}
				base := "/organizations/{organizationID}/images"
				api.With(requireOrganizationPermission(logger, authorizer, "images.manage")).Post(base, handlers.create)
				api.With(requireOrganizationPermission(logger, authorizer, "images.read")).Get(base, handlers.list)
				api.With(requireOrganizationPermission(logger, authorizer, "images.read")).Get(base+"/{imageID}", handlers.get)
				api.With(requireOrganizationPermission(logger, authorizer, "images.manage")).Post(base+"/{imageID}/versions", handlers.registerVersion)
				api.With(requireOrganizationPermission(logger, authorizer, "images.manage")).Post(base+"/{imageID}/versions/{versionID}/publish", handlers.publishVersion)
				api.With(requireOrganizationPermission(logger, authorizer, "images.manage")).Post(base+"/{imageID}/versions/{versionID}/deprecate", handlers.deprecateVersion)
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
