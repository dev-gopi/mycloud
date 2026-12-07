package api

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
)

type projectMembershipHandlers struct {
	service tenancy.ProjectMembershipApplication
}

type addProjectMemberRequest struct {
	UserID  string `json:"user_id"`
	RoleKey string `json:"role_key"`
}

func (h projectMembershipHandlers) list(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	organizationID, projectID := chi.URLParam(r, "organizationID"), chi.URLParam(r, "projectID")
	if !tenancy.IsUUID(organizationID) || !tenancy.IsUUID(projectID) {
		writeError(w, http.StatusBadRequest, "invalid_resource_id", "organization_id and project_id must be UUIDs")
		return
	}
	pageSize, pageToken, ok := parsePagination(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_pagination", "page_size must be between 1 and 100 and page_token must be a UUID")
		return
	}
	page, err := h.service.List(r.Context(), user.ID, organizationID, projectID, pageSize, pageToken)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h projectMembershipHandlers) add(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	organizationID, projectID := chi.URLParam(r, "organizationID"), chi.URLParam(r, "projectID")
	if !tenancy.IsUUID(organizationID) || !tenancy.IsUUID(projectID) {
		writeError(w, http.StatusBadRequest, "invalid_resource_id", "organization_id and project_id must be UUIDs")
		return
	}
	var request addProjectMemberRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request body must contain a valid user_id and role_key")
		return
	}
	if !tenancy.IsUUID(request.UserID) {
		writeError(w, http.StatusBadRequest, "invalid_user_id", "user_id must be a UUID")
		return
	}
	member, err := h.service.Add(r.Context(), user.ID, organizationID, projectID, request.UserID, request.RoleKey)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, member)
}

func (h projectMembershipHandlers) changeRole(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	organizationID, projectID, memberUserID := chi.URLParam(r, "organizationID"), chi.URLParam(r, "projectID"), chi.URLParam(r, "memberUserID")
	if !tenancy.IsUUID(organizationID) || !tenancy.IsUUID(projectID) || !tenancy.IsUUID(memberUserID) {
		writeError(w, http.StatusBadRequest, "invalid_resource_id", "organization_id, project_id and member_user_id must be UUIDs")
		return
	}
	var request changeMemberRoleRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request body must contain a valid role_key")
		return
	}
	member, err := h.service.ChangeRole(r.Context(), user.ID, organizationID, projectID, memberUserID, request.RoleKey)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, member)
}

func (h projectMembershipHandlers) suspend(w http.ResponseWriter, r *http.Request) {
	h.changeStatus(w, r, h.service.Suspend)
}

func (h projectMembershipHandlers) reactivate(w http.ResponseWriter, r *http.Request) {
	h.changeStatus(w, r, h.service.Reactivate)
}

func (h projectMembershipHandlers) remove(w http.ResponseWriter, r *http.Request) {
	h.changeStatus(w, r, h.service.Remove)
}

func (h projectMembershipHandlers) changeStatus(w http.ResponseWriter, r *http.Request, operation func(context.Context, string, string, string, string) (tenancy.ProjectMember, error)) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	organizationID, projectID, memberUserID := chi.URLParam(r, "organizationID"), chi.URLParam(r, "projectID"), chi.URLParam(r, "memberUserID")
	if !tenancy.IsUUID(organizationID) || !tenancy.IsUUID(projectID) || !tenancy.IsUUID(memberUserID) {
		writeError(w, http.StatusBadRequest, "invalid_resource_id", "organization_id, project_id and member_user_id must be UUIDs")
		return
	}
	member, err := operation(r.Context(), user.ID, organizationID, projectID, memberUserID)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, member)
}
