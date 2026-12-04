package api

import (
	"errors"
	"net/http"

	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/inventory"
	"github.com/dev-gopi/mycloud/internal/modules/quotas"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
	"github.com/go-chi/chi/v5"
)

type inventoryHandlers struct{ service inventory.Application }

func (h inventoryHandlers) create(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	org, project := chi.URLParam(r, "organizationID"), chi.URLParam(r, "projectID")
	if !tenancy.IsUUID(org) || !tenancy.IsUUID(project) {
		writeError(w, http.StatusBadRequest, "invalid_scope", "Organization and project identifiers must be UUIDs")
		return
	}
	var input inventory.CreateInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "The resource request body is invalid")
		return
	}
	value, err := h.service.Create(r.Context(), user.ID, org, project, input)
	if err != nil {
		writeInventoryError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, value)
}
func (h inventoryHandlers) list(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	org, project := chi.URLParam(r, "organizationID"), chi.URLParam(r, "projectID")
	if !tenancy.IsUUID(org) || !tenancy.IsUUID(project) {
		writeError(w, http.StatusBadRequest, "invalid_scope", "Organization and project identifiers must be UUIDs")
		return
	}
	values, err := h.service.List(r.Context(), user.ID, org, project)
	if err != nil {
		writeInventoryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": values})
}
func (h inventoryHandlers) get(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	org, project, id := chi.URLParam(r, "organizationID"), chi.URLParam(r, "projectID"), chi.URLParam(r, "resourceID")
	if !tenancy.IsUUID(org) || !tenancy.IsUUID(project) || !tenancy.IsUUID(id) {
		writeError(w, http.StatusBadRequest, "invalid_scope", "Organization, project and resource identifiers must be UUIDs")
		return
	}
	value, err := h.service.Get(r.Context(), user.ID, org, project, id)
	if err != nil {
		writeInventoryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}
func (h inventoryHandlers) transition(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	org, project, id := chi.URLParam(r, "organizationID"), chi.URLParam(r, "projectID"), chi.URLParam(r, "resourceID")
	if !tenancy.IsUUID(org) || !tenancy.IsUUID(project) || !tenancy.IsUUID(id) {
		writeError(w, http.StatusBadRequest, "invalid_scope", "Organization, project and resource identifiers must be UUIDs")
		return
	}
	var input inventory.TransitionInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "The lifecycle transition body is invalid")
		return
	}
	value, err := h.service.Transition(r.Context(), user.ID, org, project, id, input)
	if err != nil {
		writeInventoryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}
func (h inventoryHandlers) events(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	org, project, id := chi.URLParam(r, "organizationID"), chi.URLParam(r, "projectID"), chi.URLParam(r, "resourceID")
	if !tenancy.IsUUID(org) || !tenancy.IsUUID(project) || !tenancy.IsUUID(id) {
		writeError(w, http.StatusBadRequest, "invalid_scope", "Organization, project and resource identifiers must be UUIDs")
		return
	}
	values, err := h.service.ListEvents(r.Context(), user.ID, org, project, id)
	if err != nil {
		writeInventoryError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": values})
}
func writeInventoryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, inventory.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_resource_request", "The resource request or transition is invalid")
	case errors.Is(err, inventory.ErrForbidden):
		writeError(w, http.StatusForbidden, "permission_denied", "You do not have permission to manage this project resource")
	case errors.Is(err, inventory.ErrNotFound):
		writeError(w, http.StatusNotFound, "resource_not_found", "The project resource was not found")
	case errors.Is(err, inventory.ErrConflict):
		writeError(w, http.StatusConflict, "invalid_resource_transition", "The requested resource lifecycle transition is not allowed")
	case errors.Is(err, inventory.ErrIdempotencyConflict):
		writeError(w, http.StatusConflict, "resource_idempotency_conflict", "The idempotency key was already used for a different resource request")
	case errors.Is(err, quotas.ErrQuotaExceeded), errors.Is(err, quotas.ErrReservationExpired), errors.Is(err, quotas.ErrReservationNotActive), errors.Is(err, quotas.ErrIdempotencyConflict):
		writeError(w, http.StatusConflict, "quota_conflict", "The resource quota reservation cannot be completed")
	case errors.Is(err, quotas.ErrQuotaNotConfigured):
		writeError(w, http.StatusConflict, "quota_not_configured", "A quota limit must be configured before registering this resource")
	case errors.Is(err, quotas.ErrForbidden):
		writeError(w, http.StatusForbidden, "permission_denied", "You do not have permission to reserve this resource quota")
	case errors.Is(err, quotas.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_resource_request", "The resource quota request is invalid")
	case errors.Is(err, inventory.ErrOutcomeUnknown):
		writeError(w, http.StatusServiceUnavailable, "resource_outcome_unknown", "Retry the request with the same idempotency key to resolve its result")
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "The inventory operation could not be completed")
	}
}
