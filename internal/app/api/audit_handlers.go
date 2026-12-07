package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/dev-gopi/mycloud/internal/modules/audit"
	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
)

type auditApplication interface {
	ListOrganizationEvents(ctx context.Context, actorUserID, organizationID string, filters audit.Filters) (audit.Page, error)
}

type auditHandlers struct{ service auditApplication }

func (h auditHandlers) list(w http.ResponseWriter, r *http.Request) {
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
	query := r.URL.Query()
	pageSize := 0
	if raw := query.Get("page_size"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			writeError(w, http.StatusBadRequest, "invalid_pagination", "page_size must be between 1 and 100")
			return
		}
		pageSize = parsed
	}
	filters := audit.Filters{
		ActorUserID: query.Get("actor_user_id"), TargetUserID: query.Get("target_user_id"),
		Action: query.Get("action"), PageSize: pageSize, PageToken: query.Get("page_token"),
	}
	var err error
	if raw := query.Get("from"); raw != "" {
		parsed, parseErr := time.Parse(time.RFC3339, raw)
		if parseErr != nil {
			writeError(w, http.StatusBadRequest, "invalid_time_filter", "from must be an RFC3339 timestamp")
			return
		}
		parsed = parsed.UTC()
		filters.From = &parsed
	}
	if raw := query.Get("to"); raw != "" {
		parsed, parseErr := time.Parse(time.RFC3339, raw)
		if parseErr != nil {
			writeError(w, http.StatusBadRequest, "invalid_time_filter", "to must be an RFC3339 timestamp")
			return
		}
		parsed = parsed.UTC()
		filters.To = &parsed
	}
	if strings.TrimSpace(filters.Action) != filters.Action || len(filters.Action) > 128 {
		writeError(w, http.StatusBadRequest, "invalid_action_filter", "action must be a valid exact action name of at most 128 characters")
		return
	}
	page, err := h.service.ListOrganizationEvents(r.Context(), user.ID, organizationID, filters)
	if err != nil {
		if errors.Is(err, audit.ErrInvalidFilter) {
			writeError(w, http.StatusBadRequest, "invalid_audit_filter", "The audit filters or page token are invalid")
			return
		}
		writeError(w, http.StatusInternalServerError, "audit_history_unavailable", "Unable to load audit history")
		return
	}
	writeJSON(w, http.StatusOK, page)
}
