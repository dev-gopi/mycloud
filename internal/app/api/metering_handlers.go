package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/metering"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
)

type meteringHandlers struct {
	service metering.Application
}

func (h meteringHandlers) ingest(w http.ResponseWriter, r *http.Request) {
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

	var input metering.EventInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "The usage event body is invalid")
		return
	}
	event, err := h.service.Ingest(r.Context(), user.ID, organizationID, projectID, input)
	if err != nil {
		writeMeteringError(w, err)
		return
	}
	status := http.StatusCreated
	if event.Duplicate {
		status = http.StatusOK
	}
	writeJSON(w, status, event)
}

func (h meteringHandlers) hourly(w http.ResponseWriter, r *http.Request) {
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
	metricKey := strings.TrimSpace(r.URL.Query().Get("metric_key"))
	from, fromErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(r.URL.Query().Get("from")))
	to, toErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(r.URL.Query().Get("to")))
	if fromErr != nil || toErr != nil {
		writeError(w, http.StatusBadRequest, "invalid_time_range", "from and to must be RFC3339 timestamps aligned to UTC hours")
		return
	}
	usage, err := h.service.Hourly(r.Context(), user.ID, organizationID, projectID, metricKey, from, to)
	if err != nil {
		writeMeteringError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

func (h meteringHandlers) reconcileProject(w http.ResponseWriter, r *http.Request) {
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
	items, err := h.service.ReconcileProject(r.Context(), user.ID, organizationID, projectID)
	if err != nil {
		writeMeteringError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func writeMeteringError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, metering.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_usage_event", "The usage measurement or time range is invalid")
	case errors.Is(err, metering.ErrForbidden):
		writeError(w, http.StatusForbidden, "permission_denied", "You do not have permission to ingest or read project usage")
	case errors.Is(err, metering.ErrNotFound):
		writeError(w, http.StatusNotFound, "metric_not_found", "The metering metric or project scope was not found")
	case errors.Is(err, metering.ErrIdempotencyConflict):
		writeError(w, http.StatusConflict, "source_event_conflict", "The source event identifier was already used for a different measurement")
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "The metering operation could not be completed")
	}
}
