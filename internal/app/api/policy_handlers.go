package api

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/dev-gopi/mycloud/internal/modules/iam"
	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
)

type policyHandlers struct{ service iam.PolicyApplication }

func (h policyHandlers) list(w http.ResponseWriter, r *http.Request) {
	user, organizationID, ok := policyRequestIdentity(w, r)
	if !ok {
		return
	}
	items, err := h.service.ListPolicies(r.Context(), user, organizationID)
	if err != nil {
		writePolicyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h policyHandlers) create(w http.ResponseWriter, r *http.Request) {
	user, organizationID, ok := policyRequestIdentity(w, r)
	if !ok {
		return
	}
	var input iam.CreatePolicyInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_policy", "Request body must contain a valid custom IAM policy")
		return
	}
	policy, err := h.service.CreatePolicy(r.Context(), user, organizationID, input)
	if err != nil {
		writePolicyError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, policy)
}

func (h policyHandlers) update(w http.ResponseWriter, r *http.Request) {
	user, organizationID, ok := policyRequestIdentity(w, r)
	if !ok {
		return
	}
	policyID := chi.URLParam(r, "policyID")
	if !tenancy.IsUUID(policyID) {
		writeError(w, http.StatusBadRequest, "invalid_policy_id", "policy_id must be a UUID")
		return
	}
	var input iam.UpdatePolicyInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_policy", "Request body must contain a valid policy name, description and document")
		return
	}
	policy, err := h.service.UpdatePolicy(r.Context(), user, organizationID, policyID, input)
	if err != nil {
		writePolicyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, policy)
}

func (h policyHandlers) delete(w http.ResponseWriter, r *http.Request) {
	user, organizationID, ok := policyRequestIdentity(w, r)
	if !ok {
		return
	}
	policyID := chi.URLParam(r, "policyID")
	if !tenancy.IsUUID(policyID) {
		writeError(w, http.StatusBadRequest, "invalid_policy_id", "policy_id must be a UUID")
		return
	}
	if err := h.service.DeletePolicy(r.Context(), user, organizationID, policyID); err != nil {
		writePolicyError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h policyHandlers) listBindings(w http.ResponseWriter, r *http.Request) {
	user, organizationID, ok := policyRequestIdentity(w, r)
	if !ok {
		return
	}
	policyID := chi.URLParam(r, "policyID")
	if !tenancy.IsUUID(policyID) {
		writeError(w, http.StatusBadRequest, "invalid_policy_id", "policy_id must be a UUID")
		return
	}
	items, err := h.service.ListPolicyBindings(r.Context(), user, organizationID, policyID)
	if err != nil {
		writePolicyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h policyHandlers) attach(w http.ResponseWriter, r *http.Request) {
	user, organizationID, ok := policyRequestIdentity(w, r)
	if !ok {
		return
	}
	policyID := chi.URLParam(r, "policyID")
	if !tenancy.IsUUID(policyID) {
		writeError(w, http.StatusBadRequest, "invalid_policy_id", "policy_id must be a UUID")
		return
	}
	var input iam.AttachPolicyInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_policy_binding", "Request body must contain principal_type and principal_id")
		return
	}
	binding, err := h.service.AttachPolicy(r.Context(), user, organizationID, policyID, input)
	if err != nil {
		writePolicyError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, binding)
}

func (h policyHandlers) detach(w http.ResponseWriter, r *http.Request) {
	user, organizationID, ok := policyRequestIdentity(w, r)
	if !ok {
		return
	}
	bindingID := chi.URLParam(r, "bindingID")
	if !tenancy.IsUUID(bindingID) {
		writeError(w, http.StatusBadRequest, "invalid_binding_id", "binding_id must be a UUID")
		return
	}
	if err := h.service.DetachPolicy(r.Context(), user, organizationID, bindingID); err != nil {
		writePolicyError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func policyRequestIdentity(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	user, ok := identity.AuthenticatedUserFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_principal", "Authenticated user is unavailable")
		return "", "", false
	}
	organizationID := chi.URLParam(r, "organizationID")
	if !tenancy.IsUUID(organizationID) {
		writeError(w, http.StatusBadRequest, "invalid_organization_id", "organization_id must be a UUID")
		return "", "", false
	}
	return user.ID, organizationID, true
}

func writePolicyError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, iam.ErrInvalidPolicy):
		writeError(w, http.StatusBadRequest, "invalid_policy", "The policy document, scope, name or permission action is invalid")
	case errors.Is(err, iam.ErrPolicyNotFound):
		writeError(w, http.StatusNotFound, "policy_not_found", "The IAM policy or attachment was not found")
	case errors.Is(err, iam.ErrPolicyConflict):
		writeError(w, http.StatusConflict, "policy_conflict", "The IAM policy name or attachment already exists, or its principal is outside the required scope")
	default:
		writeError(w, http.StatusInternalServerError, "iam_policy_operation_failed", "Unable to complete the IAM policy operation")
	}
}
