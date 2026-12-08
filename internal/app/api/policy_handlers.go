package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/dev-gopi/mycloud/internal/modules/iam"
	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
)

type policyHandlers struct {
	service    iam.PolicyApplication
	authorizer iam.Authorizer
}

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

func (h policyHandlers) catalog(w http.ResponseWriter, r *http.Request) {
	user, organizationID, ok := policyRequestIdentity(w, r)
	if !ok {
		return
	}
	scopeType := r.URL.Query().Get("scope_type")
	catalog, err := h.service.ListPolicyCatalog(r.Context(), user, organizationID, scopeType)
	if err != nil {
		writePolicyError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, catalog)
}

type evaluateAccessInput struct {
	SubjectUserID string `json:"subject_user_id"`
	Action        string `json:"action"`
	ScopeType     string `json:"scope_type"`
	ProjectID     string `json:"project_id,omitempty"`
}

type compareAccessInput struct {
	SubjectUserIDs []string `json:"subject_user_ids"`
	Actions        []string `json:"actions"`
	ScopeType      string   `json:"scope_type"`
	ProjectID      string   `json:"project_id,omitempty"`
}

type comparedAccessDecision struct {
	Action   string       `json:"action"`
	Decision iam.Decision `json:"decision"`
}

type comparedAccessSubject struct {
	SubjectUserID string                   `json:"subject_user_id"`
	Decisions     []comparedAccessDecision `json:"decisions"`
}

func (h policyHandlers) evaluate(w http.ResponseWriter, r *http.Request) {
	_, organizationID, ok := policyRequestIdentity(w, r)
	if !ok {
		return
	}
	if h.authorizer == nil {
		writeError(w, http.StatusServiceUnavailable, "authorization_unavailable", "Authorization is not configured")
		return
	}
	var input evaluateAccessInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_access_check", "Request body must contain a subject user, action and scope")
		return
	}
	request := iam.AuthorizationRequest{
		SubjectUserID: input.SubjectUserID,
		Action:        input.Action,
		Scope: iam.Scope{
			Type:           input.ScopeType,
			OrganizationID: organizationID,
			ProjectID:      input.ProjectID,
		},
	}
	if err := request.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_access_check", "The subject, action or scope is invalid")
		return
	}
	decision, err := h.authorizer.Authorize(r.Context(), request)
	if err != nil {
		if errors.Is(err, iam.ErrInvalidRequest) {
			writeError(w, http.StatusBadRequest, "invalid_access_check", "The subject, action or scope is invalid")
			return
		}
		writeError(w, http.StatusServiceUnavailable, "authorization_unavailable", "Unable to evaluate effective access")
		return
	}
	result := map[string]any{
		"subject_user_id": input.SubjectUserID,
		"action":          input.Action,
		"scope_type":      input.ScopeType,
		"organization_id": organizationID,
		"decision":        decision,
	}
	if input.ProjectID != "" {
		result["project_id"] = input.ProjectID
	}
	writeJSON(w, http.StatusOK, result)
}

// compare evaluates the same permission catalogue for two organization
// members. It is read-only and uses the same authorization decision point as
// protected API requests; the browser never reimplements policy evaluation.
func (h policyHandlers) compare(w http.ResponseWriter, r *http.Request) {
	_, organizationID, ok := policyRequestIdentity(w, r)
	if !ok {
		return
	}
	if h.authorizer == nil {
		writeError(w, http.StatusServiceUnavailable, "authorization_unavailable", "Authorization is not configured")
		return
	}
	var input compareAccessInput
	if err := decodeJSON(w, r, &input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_access_comparison", "Request body must contain two users, permission actions and a scope")
		return
	}
	if len(input.SubjectUserIDs) != 2 || strings.EqualFold(input.SubjectUserIDs[0], input.SubjectUserIDs[1]) || len(input.Actions) == 0 || len(input.Actions) > 100 {
		writeError(w, http.StatusBadRequest, "invalid_access_comparison", "Select two different users and between 1 and 100 permission actions")
		return
	}
	for _, subjectID := range input.SubjectUserIDs {
		if !tenancy.IsUUID(subjectID) {
			writeError(w, http.StatusBadRequest, "invalid_access_comparison", "Each subject_user_id must be a UUID")
			return
		}
	}

	seenActions := make(map[string]struct{}, len(input.Actions))
	for _, action := range input.Actions {
		if _, exists := seenActions[action]; exists {
			writeError(w, http.StatusBadRequest, "invalid_access_comparison", "Permission actions must not contain duplicates")
			return
		}
		seenActions[action] = struct{}{}
		request := iam.AuthorizationRequest{
			SubjectUserID: input.SubjectUserIDs[0],
			Action:        action,
			Scope: iam.Scope{
				Type:           input.ScopeType,
				OrganizationID: organizationID,
				ProjectID:      input.ProjectID,
			},
		}
		if err := request.Validate(); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_access_comparison", "A permission action or scope is invalid")
			return
		}
	}

	result := make([]comparedAccessSubject, 0, 2)
	for _, subjectID := range input.SubjectUserIDs {
		subject := comparedAccessSubject{
			SubjectUserID: subjectID,
			Decisions:     make([]comparedAccessDecision, 0, len(input.Actions)),
		}
		for _, action := range input.Actions {
			request := iam.AuthorizationRequest{
				SubjectUserID: subjectID,
				Action:        action,
				Scope: iam.Scope{
					Type:           input.ScopeType,
					OrganizationID: organizationID,
					ProjectID:      input.ProjectID,
				},
			}
			decision, err := h.authorizer.Authorize(r.Context(), request)
			if err != nil {
				if errors.Is(err, iam.ErrInvalidRequest) {
					writeError(w, http.StatusBadRequest, "invalid_access_comparison", "A permission action or scope is invalid")
					return
				}
				writeError(w, http.StatusServiceUnavailable, "authorization_unavailable", "Unable to compare effective access")
				return
			}
			subject.Decisions = append(subject.Decisions, comparedAccessDecision{Action: action, Decision: decision})
		}
		result = append(result, subject)
	}

	response := map[string]any{
		"scope_type":      input.ScopeType,
		"organization_id": organizationID,
		"subjects":        result,
	}
	if input.ProjectID != "" {
		response["project_id"] = input.ProjectID
	}
	writeJSON(w, http.StatusOK, response)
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
