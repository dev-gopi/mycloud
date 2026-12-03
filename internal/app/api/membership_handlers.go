package api

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/your-org/mycloud/internal/modules/identity"
	"github.com/your-org/mycloud/internal/modules/tenancy"
)

type membershipHandlers struct {
	service tenancy.MembershipApplication
}

type changeMemberRoleRequest struct {
	RoleKey string `json:"role_key"`
}

func (h membershipHandlers) list(w http.ResponseWriter, r *http.Request) {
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
	page, err := h.service.List(r.Context(), user.ID, organizationID, pageSize, pageToken)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h membershipHandlers) changeRole(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	organizationID := chi.URLParam(r, "organizationID")
	memberUserID := chi.URLParam(r, "memberUserID")
	if !tenancy.IsUUID(organizationID) || !tenancy.IsUUID(memberUserID) {
		writeError(w, http.StatusBadRequest, "invalid_resource_id", "organization_id and member_user_id must be UUIDs")
		return
	}
	var request changeMemberRoleRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request body must contain a valid role_key")
		return
	}
	member, err := h.service.ChangeRole(r.Context(), user.ID, organizationID, memberUserID, request.RoleKey)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, member)
}

func (h membershipHandlers) suspend(w http.ResponseWriter, r *http.Request) {
	h.changeStatus(w, r, h.service.Suspend)
}

func (h membershipHandlers) reactivate(w http.ResponseWriter, r *http.Request) {
	h.changeStatus(w, r, h.service.Reactivate)
}

func (h membershipHandlers) remove(w http.ResponseWriter, r *http.Request) {
	h.changeStatus(w, r, h.service.Remove)
}

func (h membershipHandlers) changeStatus(w http.ResponseWriter, r *http.Request, operation func(context.Context, string, string, string) (tenancy.OrganizationMember, error)) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	organizationID := chi.URLParam(r, "organizationID")
	memberUserID := chi.URLParam(r, "memberUserID")
	if !tenancy.IsUUID(organizationID) || !tenancy.IsUUID(memberUserID) {
		writeError(w, http.StatusBadRequest, "invalid_resource_id", "organization_id and member_user_id must be UUIDs")
		return
	}
	member, err := operation(r.Context(), user.ID, organizationID, memberUserID)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, member)
}
