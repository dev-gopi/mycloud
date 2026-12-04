package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/quotas"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
)

type quotaHandlers struct {
	service quotas.Application
}

type setQuotaLimitRequest struct {
	HardLimit *int64 `json:"hard_limit"`
}

func (h quotaHandlers) listOrganization(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	organizationID := chi.URLParam(r, "organizationID")
	if !tenancy.IsUUID(organizationID) {
		writeError(w, http.StatusBadRequest, "invalid_organization_id", "organization_id must be a UUID")
		return
	}
	views, err := h.service.List(r.Context(), user.ID, organizationID, "")
	if err != nil {
		writeQuotaError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": views})
}

func (h quotaHandlers) listOrganizationUsage(w http.ResponseWriter, r *http.Request) {
	h.listOrganization(w, r)
}

func (h quotaHandlers) listProject(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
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
	views, err := h.service.List(r.Context(), user.ID, organizationID, projectID)
	if err != nil {
		writeQuotaError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": views})
}

func (h quotaHandlers) listProjectUsage(w http.ResponseWriter, r *http.Request) {
	h.listProject(w, r)
}

func (h quotaHandlers) setOrganizationLimit(w http.ResponseWriter, r *http.Request) {
	h.setLimit(w, r, "")
}

func (h quotaHandlers) setProjectLimit(w http.ResponseWriter, r *http.Request) {
	projectID := chi.URLParam(r, "projectID")
	if !tenancy.IsUUID(projectID) {
		writeError(w, http.StatusBadRequest, "invalid_project_id", "project_id must be a UUID")
		return
	}
	h.setLimit(w, r, projectID)
}

func (h quotaHandlers) setLimit(w http.ResponseWriter, r *http.Request, projectID string) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	organizationID := chi.URLParam(r, "organizationID")
	resourceKey := strings.TrimSpace(chi.URLParam(r, "resourceKey"))
	if !tenancy.IsUUID(organizationID) {
		writeError(w, http.StatusBadRequest, "invalid_organization_id", "organization_id must be a UUID")
		return
	}
	if err := quotas.ValidateResourceKey(resourceKey); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_resource_key", "resource_key is invalid")
		return
	}
	var request setQuotaLimitRequest
	if err := decodeJSON(w, r, &request); err != nil || request.HardLimit == nil || *request.HardLimit < 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "hard_limit must be a non-negative integer")
		return
	}
	view, err := h.service.SetLimit(r.Context(), user.ID, organizationID, projectID, resourceKey, *request.HardLimit)
	if err != nil {
		writeQuotaError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func writeQuotaError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, quotas.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_quota_request", "The quota request is invalid")
	case errors.Is(err, quotas.ErrForbidden):
		writeError(w, http.StatusForbidden, "permission_denied", "You do not have permission to manage or read this quota")
	case errors.Is(err, quotas.ErrNotFound):
		writeError(w, http.StatusNotFound, "quota_resource_not_found", "The quota resource or scope was not found")
	case errors.Is(err, quotas.ErrQuotaNotConfigured):
		writeError(w, http.StatusConflict, "quota_not_configured", "An organization quota must be configured before resource reservation")
	case errors.Is(err, quotas.ErrQuotaExceeded):
		writeError(w, http.StatusConflict, "quota_exceeded", "The requested resources exceed the configured quota")
	case errors.Is(err, quotas.ErrLimitBelowUsage):
		writeError(w, http.StatusConflict, "quota_below_usage", "The limit cannot be lower than allocated plus reserved usage")
	case errors.Is(err, quotas.ErrIdempotencyConflict):
		writeError(w, http.StatusConflict, "idempotency_conflict", "The idempotency key was already used for a different request")
	case errors.Is(err, quotas.ErrReservationExpired):
		writeError(w, http.StatusConflict, "reservation_expired", "The resource reservation expired before it could be committed")
	case errors.Is(err, quotas.ErrReservationNotActive):
		writeError(w, http.StatusConflict, "reservation_not_active", "The resource reservation is no longer active")
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "The quota operation could not be completed")
	}
}
