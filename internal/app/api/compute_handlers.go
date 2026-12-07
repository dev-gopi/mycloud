package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/dev-gopi/mycloud/internal/modules/compute"
	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
	"github.com/go-chi/chi/v5"
)

type computeHandlers struct{ service compute.Application }

func (h computeHandlers) register(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	orgID := chi.URLParam(r, "organizationID")
	if !tenancy.IsUUID(orgID) {
		writeError(w, http.StatusBadRequest, "invalid_organization_id", "organization_id must be a UUID")
		return
	}
	var input compute.RegisterHostInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Host registration body is invalid")
		return
	}
	result, err := h.service.Register(r.Context(), user.ID, orgID, input)
	if err != nil {
		writeComputeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

func (h computeHandlers) list(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	orgID := chi.URLParam(r, "organizationID")
	if !tenancy.IsUUID(orgID) {
		writeError(w, http.StatusBadRequest, "invalid_organization_id", "organization_id must be a UUID")
		return
	}
	items, err := h.service.List(r.Context(), user.ID, orgID)
	if err != nil {
		writeComputeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h computeHandlers) get(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	orgID, hostID := chi.URLParam(r, "organizationID"), chi.URLParam(r, "hostID")
	if !tenancy.IsUUID(orgID) || !tenancy.IsUUID(hostID) {
		writeError(w, http.StatusBadRequest, "invalid_host_scope", "Organization and host identifiers must be UUIDs")
		return
	}
	host, err := h.service.Get(r.Context(), user.ID, orgID, hostID)
	if err != nil {
		writeComputeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, host)
}

func (h computeHandlers) setStatus(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	orgID, hostID := chi.URLParam(r, "organizationID"), chi.URLParam(r, "hostID")
	if !tenancy.IsUUID(orgID) || !tenancy.IsUUID(hostID) {
		writeError(w, http.StatusBadRequest, "invalid_host_scope", "Organization and host identifiers must be UUIDs")
		return
	}
	var input compute.SetHostStatusInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Host status body is invalid")
		return
	}
	host, err := h.service.SetStatus(r.Context(), user.ID, orgID, hostID, input)
	if err != nil {
		writeComputeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, host)
}

type computeInternalHandlers struct{ service compute.Application }

func (h computeInternalHandlers) heartbeat(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "hostID")
	if !tenancy.IsUUID(hostID) {
		writeError(w, http.StatusBadRequest, "invalid_host_id", "host_id must be a UUID")
		return
	}
	parts := strings.Fields(r.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		writeError(w, http.StatusUnauthorized, "invalid_host_credential", "Host credential is missing or invalid")
		return
	}
	var capacity compute.Capacity
	if err := decodeJSON(w, r, &capacity); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_heartbeat", "Heartbeat body is invalid")
		return
	}
	if err := h.service.Heartbeat(r.Context(), hostID, parts[1], capacity); err != nil {
		writeComputeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeComputeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, compute.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_compute_request", "The compute host request is invalid")
	case errors.Is(err, compute.ErrUnauthorized):
		writeError(w, http.StatusUnauthorized, "invalid_host_credential", "Host credential is invalid or the host is disabled")
	case errors.Is(err, compute.ErrForbidden):
		writeError(w, http.StatusForbidden, "permission_denied", "You do not have permission to manage compute hosts")
	case errors.Is(err, compute.ErrNotFound):
		writeError(w, http.StatusNotFound, "compute_host_not_found", "The compute host was not found")
	case errors.Is(err, compute.ErrConflict):
		writeError(w, http.StatusConflict, "compute_host_conflict", "A compute host with that name already exists or the requested state conflicts")
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "The compute host operation could not be completed")
	}
}
