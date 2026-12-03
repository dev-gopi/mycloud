package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
)

type tenancyHandlers struct {
	service tenancy.Service
}

type resourceRequest struct {
	Name string `json:"name"`
	Slug string `json:"slug"`
}

func (h tenancyHandlers) createOrganization(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	var request resourceRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request body must contain valid name and slug fields")
		return
	}
	org, err := h.service.CreateOrganization(r.Context(), user.ID, request.Name, request.Slug)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, org)
}

func (h tenancyHandlers) listOrganizations(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	pageSize, pageToken, ok := parsePagination(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_pagination", "page_size must be between 1 and 100 and page_token must be a UUID")
		return
	}
	page, err := h.service.ListOrganizations(r.Context(), user.ID, pageSize, pageToken)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h tenancyHandlers) getOrganization(w http.ResponseWriter, r *http.Request) {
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
	org, err := h.service.GetOrganization(r.Context(), user.ID, organizationID)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, org)
}

func (h tenancyHandlers) createProject(w http.ResponseWriter, r *http.Request) {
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
	var request resourceRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request body must contain valid name and slug fields")
		return
	}
	project, err := h.service.CreateProject(r.Context(), user.ID, organizationID, request.Name, request.Slug)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, project)
}

func (h tenancyHandlers) listProjects(w http.ResponseWriter, r *http.Request) {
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
	pageSize, pageToken, ok := parsePagination(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_pagination", "page_size must be between 1 and 100 and page_token must be a UUID")
		return
	}
	page, err := h.service.ListProjects(r.Context(), user.ID, organizationID, pageSize, pageToken)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h tenancyHandlers) getProject(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	projectID := chi.URLParam(r, "projectID")
	if !tenancy.IsUUID(projectID) {
		writeError(w, http.StatusBadRequest, "invalid_project_id", "project_id must be a UUID")
		return
	}
	project, err := h.service.GetProject(r.Context(), user.ID, projectID)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, project)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, destination any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain exactly one JSON value")
	}
	return nil
}

func parsePagination(r *http.Request) (int, string, bool) {
	pageSize := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("page_size")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100 {
			return 0, "", false
		}
		pageSize = parsed
	}
	pageToken := strings.TrimSpace(r.URL.Query().Get("page_token"))
	if pageToken != "" && !tenancy.IsUUID(pageToken) {
		return 0, "", false
	}
	return pageSize, pageToken, true
}

func writeTenancyError(w http.ResponseWriter, err error) {
	var rateLimitErr *tenancy.RateLimitError
	if errors.As(err, &rateLimitErr) {
		retrySeconds := int(rateLimitErr.RetryAfter.Seconds())
		if retrySeconds < 1 {
			retrySeconds = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retrySeconds))
		writeError(w, http.StatusTooManyRequests, "rate_limit_exceeded", "Too many requests; retry after the indicated delay")
		return
	}
	switch {
	case errors.Is(err, tenancy.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_request", "The supplied resource attributes are invalid")
	case errors.Is(err, tenancy.ErrConflict):
		writeError(w, http.StatusConflict, "resource_conflict", "The requested operation conflicts with the current resource state")
	case errors.Is(err, tenancy.ErrNotFound):
		writeError(w, http.StatusNotFound, "resource_not_found", "The requested resource was not found")
	case errors.Is(err, tenancy.ErrEmailNotVerified):
		writeError(w, http.StatusForbidden, "email_verification_required", "A verified email address is required to accept this invitation")
	case errors.Is(err, tenancy.ErrInvitationEmailMismatch):
		writeError(w, http.StatusForbidden, "invitation_email_mismatch", "Sign in with the verified email address to which this invitation was sent")
	case errors.Is(err, tenancy.ErrForbidden):
		writeError(w, http.StatusForbidden, "permission_denied", "You do not have permission to perform this operation")
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "The operation could not be completed")
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{
		"code": code, "message": message,
	}})
}
