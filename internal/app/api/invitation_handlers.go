package api

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/your-org/mycloud/internal/modules/identity"
	"github.com/your-org/mycloud/internal/modules/tenancy"
)

type invitationHandlers struct {
	service tenancy.InvitationApplication
}

type acceptInvitationRequest struct {
	Token string `json:"token"`
}

type createInvitationRequest struct {
	Email   string `json:"email"`
	RoleKey string `json:"role_key"`
}

func (h invitationHandlers) create(w http.ResponseWriter, r *http.Request) {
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
	var request createInvitationRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request body must contain valid email and role_key fields")
		return
	}
	result, err := h.service.Create(r.Context(), user.ID, organizationID, request.Email, request.RoleKey)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

func (h invitationHandlers) list(w http.ResponseWriter, r *http.Request) {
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

func (h invitationHandlers) revoke(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	organizationID := chi.URLParam(r, "organizationID")
	invitationID := chi.URLParam(r, "invitationID")
	if !tenancy.IsUUID(organizationID) {
		writeError(w, http.StatusBadRequest, "invalid_organization_id", "organization_id must be a UUID")
		return
	}
	if !tenancy.IsUUID(invitationID) {
		writeError(w, http.StatusBadRequest, "invalid_invitation_id", "invitation_id must be a UUID")
		return
	}
	invitation, err := h.service.Revoke(r.Context(), user.ID, organizationID, invitationID)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, invitation)
}

func (h invitationHandlers) resend(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	organizationID := chi.URLParam(r, "organizationID")
	invitationID := chi.URLParam(r, "invitationID")
	if !tenancy.IsUUID(organizationID) {
		writeError(w, http.StatusBadRequest, "invalid_organization_id", "organization_id must be a UUID")
		return
	}
	if !tenancy.IsUUID(invitationID) {
		writeError(w, http.StatusBadRequest, "invalid_invitation_id", "invitation_id must be a UUID")
		return
	}
	result, err := h.service.Resend(r.Context(), user.ID, organizationID, invitationID)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h invitationHandlers) accept(w http.ResponseWriter, r *http.Request) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return
	}
	var request acceptInvitationRequest
	if err := decodeJSON(w, r, &request); err != nil || strings.TrimSpace(request.Token) == "" || len(request.Token) > 128 {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request body must contain a valid invitation token")
		return
	}
	result, err := h.service.Accept(r.Context(), user.ID, user.Email, user.EmailVerified, request.Token)
	if err != nil {
		writeTenancyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
