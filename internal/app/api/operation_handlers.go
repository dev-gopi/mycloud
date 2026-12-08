package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/inventory"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
	"github.com/go-chi/chi/v5"
)

type operationHandlers struct {
	service inventory.OperationApplication
}

func (h operationHandlers) list(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	organizationID := chi.URLParam(r, "organizationID")
	projectID := chi.URLParam(r, "projectID")
	if !tenancy.IsUUID(organizationID) || !tenancy.IsUUID(projectID) {
		writeError(w, http.StatusBadRequest, "invalid_scope", "Organization and project identifiers must be UUIDs")
		return
	}
	filters := inventory.OperationFilters{Status: strings.TrimSpace(r.URL.Query().Get("status")), PageSize: 50, PageToken: strings.TrimSpace(r.URL.Query().Get("page_token"))}
	if raw := strings.TrimSpace(r.URL.Query().Get("page_size")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			writeError(w, http.StatusBadRequest, "invalid_pagination", "page_size must be between 1 and 100")
			return
		}
		filters.PageSize = parsed
	}
	page, err := h.service.ListOperations(r.Context(), user.ID, organizationID, projectID, filters)
	if err != nil {
		writeOperationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h operationHandlers) get(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	organizationID, projectID, operationID := chi.URLParam(r, "organizationID"), chi.URLParam(r, "projectID"), chi.URLParam(r, "operationID")
	if !tenancy.IsUUID(organizationID) || !tenancy.IsUUID(projectID) || !tenancy.IsUUID(operationID) {
		writeError(w, http.StatusBadRequest, "invalid_identifier", "Organization, project and operation identifiers must be UUIDs")
		return
	}
	operation, err := h.service.GetOperation(r.Context(), user.ID, organizationID, projectID, operationID)
	if err != nil {
		writeOperationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, operation)
}

func (h operationHandlers) attempts(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	organizationID, projectID, operationID := chi.URLParam(r, "organizationID"), chi.URLParam(r, "projectID"), chi.URLParam(r, "operationID")
	if !tenancy.IsUUID(organizationID) || !tenancy.IsUUID(projectID) || !tenancy.IsUUID(operationID) {
		writeError(w, http.StatusBadRequest, "invalid_identifier", "Organization, project and operation identifiers must be UUIDs")
		return
	}
	items, err := h.service.ListOperationAttempts(r.Context(), user.ID, organizationID, projectID, operationID)
	if err != nil {
		writeOperationError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h operationHandlers) retry(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	organizationID, projectID, operationID := chi.URLParam(r, "organizationID"), chi.URLParam(r, "projectID"), chi.URLParam(r, "operationID")
	if !tenancy.IsUUID(organizationID) || !tenancy.IsUUID(projectID) || !tenancy.IsUUID(operationID) {
		writeError(w, http.StatusBadRequest, "invalid_identifier", "Organization, project and operation identifiers must be UUIDs")
		return
	}
	operation, err := h.service.RetryOperation(r.Context(), user.ID, organizationID, projectID, operationID)
	if err != nil {
		writeOperationError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, operation)
}

func writeOperationError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, inventory.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_operation_filter", "The operation filter or identifier is invalid")
	case errors.Is(err, inventory.ErrForbidden):
		writeError(w, http.StatusForbidden, "permission_denied", "You do not have permission to inspect or manage this operation")
	case errors.Is(err, inventory.ErrNotFound):
		writeError(w, http.StatusNotFound, "operation_not_found", "The operation was not found in this project")
	case errors.Is(err, inventory.ErrOperationNotRetryable):
		writeError(w, http.StatusConflict, "operation_not_retryable", "Only a failed cleanup operation can be manually retried")
	case errors.Is(err, inventory.ErrConflict):
		writeError(w, http.StatusConflict, "operation_conflict", "The resource state does not allow this operation")
	default:
		writeError(w, http.StatusInternalServerError, "operation_history_unavailable", "The operation history could not be loaded")
	}
}
