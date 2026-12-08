package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dev-gopi/mycloud/internal/modules/iam"
	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/go-chi/chi/v5"
)

func policyHandlerRequest(method, body string, organizationID string) *http.Request {
	req := httptest.NewRequest(method, "/organizations/"+organizationID+"/iam/evaluate", strings.NewReader(body))
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("organizationID", organizationID)
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx)
	ctx = identity.WithAuthenticatedUser(ctx, identity.User{ID: testUserID, Status: "active"})
	return req.WithContext(ctx)
}

func TestEvaluateEffectiveAccessUsesTheSelectedSubject(t *testing.T) {
	organizationID := "292906f7-d3f4-4a29-88a2-702663486162"
	subjectID := "6dd98f75-17cc-433a-9c3e-a50de12a7a4d"
	authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: true, Reason: "matched_custom_policy"}}
	handler := policyHandlers{authorizer: authorizer}
	body := `{"subject_user_id":"` + subjectID + `","action":"compute.instances.read","scope_type":"organization"}`
	response := httptest.NewRecorder()
	handler.evaluate(response, policyHandlerRequest(http.MethodPost, body, organizationID))

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s; want %d", response.Code, response.Body.String(), http.StatusOK)
	}
	if len(authorizer.requests) != 1 {
		t.Fatalf("authorization calls = %d, want 1", len(authorizer.requests))
	}
	request := authorizer.requests[0]
	if request.SubjectUserID != subjectID || request.Action != "compute.instances.read" || request.Scope.OrganizationID != organizationID || request.Scope.Type != iam.ScopeOrganization {
		t.Fatalf("authorization request = %+v, does not match selected identity and scope", request)
	}
	if !strings.Contains(response.Body.String(), `"allowed":true`) || !strings.Contains(response.Body.String(), "matched_custom_policy") {
		t.Fatalf("response does not expose the effective decision: %s", response.Body.String())
	}
	if strings.Contains(response.Body.String(), `"project_id"`) {
		t.Fatalf("organization decision should omit project_id: %s", response.Body.String())
	}
}

func TestEvaluateEffectiveAccessIncludesProjectIDForProjectScope(t *testing.T) {
	organizationID := "292906f7-d3f4-4a29-88a2-702663486162"
	projectID := "7d7f3470-29c4-4f24-b431-bb50d5e58de8"
	subjectID := "6dd98f75-17cc-433a-9c3e-a50de12a7a4d"
	authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: false, Reason: "no_matching_allow"}}
	handler := policyHandlers{authorizer: authorizer}
	body := `{"subject_user_id":"` + subjectID + `","action":"compute.instances.read","scope_type":"project","project_id":"` + projectID + `"}`
	response := httptest.NewRecorder()
	handler.evaluate(response, policyHandlerRequest(http.MethodPost, body, organizationID))

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s; want %d", response.Code, response.Body.String(), http.StatusOK)
	}
	if !strings.Contains(response.Body.String(), `"project_id":"`+projectID+`"`) {
		t.Fatalf("project decision should include project_id: %s", response.Body.String())
	}
}

func TestEvaluateEffectiveAccessRejectsProjectScopeWithoutProject(t *testing.T) {
	organizationID := "292906f7-d3f4-4a29-88a2-702663486162"
	subjectID := "6dd98f75-17cc-433a-9c3e-a50de12a7a4d"
	authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: true}}
	handler := policyHandlers{authorizer: authorizer}
	body := `{"subject_user_id":"` + subjectID + `","action":"compute.instances.read","scope_type":"project"}`
	response := httptest.NewRecorder()
	handler.evaluate(response, policyHandlerRequest(http.MethodPost, body, organizationID))

	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body=%s; want %d", response.Code, response.Body.String(), http.StatusBadRequest)
	}
	if len(authorizer.requests) != 0 {
		t.Fatalf("invalid request reached the authorizer: %+v", authorizer.requests)
	}
}

func TestEvaluateEffectiveAccessFailsClosedWithoutAuthorizer(t *testing.T) {
	organizationID := "292906f7-d3f4-4a29-88a2-702663486162"
	subjectID := "6dd98f75-17cc-433a-9c3e-a50de12a7a4d"
	handler := policyHandlers{}
	body := `{"subject_user_id":"` + subjectID + `","action":"compute.instances.read","scope_type":"organization"}`
	response := httptest.NewRecorder()
	handler.evaluate(response, policyHandlerRequest(http.MethodPost, body, organizationID))

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body=%s; want %d", response.Code, response.Body.String(), http.StatusServiceUnavailable)
	}
}

func TestEffectiveAccessRouteRequiresReadPermissionAndEvaluatesTarget(t *testing.T) {
	organizationID := "292906f7-d3f4-4a29-88a2-702663486162"
	subjectID := "6dd98f75-17cc-433a-9c3e-a50de12a7a4d"
	authorizer := &fakeIAMAuthorizer{decisions: []iam.Decision{
		{Allowed: true, Reason: "matched_role_permission"},
		{Allowed: false, Reason: "explicit_policy_deny"},
	}}
	router := NewRouter(RouterDeps{
		Logger:     testAuthorizationLogger(),
		DB:         fakeReadiness{},
		Version:    "test",
		Verifier:   fakeTokenVerifier{},
		Users:      fakeUserSynchronizer{},
		Authorizer: authorizer,
	})
	body := `{"subject_user_id":"` + subjectID + `","action":"compute.instances.read","scope_type":"organization"}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/organizations/"+organizationID+"/iam/evaluate", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer valid-test-token")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s; want %d", response.Code, response.Body.String(), http.StatusOK)
	}
	if len(authorizer.requests) != 2 {
		t.Fatalf("authorization calls = %d, want permission check and subject evaluation", len(authorizer.requests))
	}
	if authorizer.requests[0].SubjectUserID != testUserID || authorizer.requests[0].Action != "iam.policies.read" {
		t.Fatalf("route permission check = %+v", authorizer.requests[0])
	}
	if authorizer.requests[1].SubjectUserID != subjectID || authorizer.requests[1].Action != "compute.instances.read" {
		t.Fatalf("subject evaluation = %+v", authorizer.requests[1])
	}
	if !strings.Contains(response.Body.String(), "explicit_policy_deny") {
		t.Fatalf("effective deny reason missing from response: %s", response.Body.String())
	}
}

func TestCompareEffectiveAccessUsesBothSelectedSubjectsAndEveryAction(t *testing.T) {
	organizationID := "292906f7-d3f4-4a29-88a2-702663486162"
	firstUserID := "6dd98f75-17cc-433a-9c3e-a50de12a7a4d"
	secondUserID := "7dd98f75-17cc-433a-9c3e-a50de12a7a4d"
	authorizer := &fakeIAMAuthorizer{decisions: []iam.Decision{
		{Allowed: true, Reason: "matched_role_permission"},
		{Allowed: false, Reason: "no_matching_role_or_policy"},
		{Allowed: true, Reason: "matched_custom_policy"},
		{Allowed: false, Reason: "explicit_policy_deny"},
	}}
	handler := policyHandlers{authorizer: authorizer}
	body := `{"subject_user_ids":["` + firstUserID + `","` + secondUserID + `"],"actions":["compute.instances.read","compute.instances.delete"],"scope_type":"organization"}`
	response := httptest.NewRecorder()
	handler.compare(response, policyHandlerRequest(http.MethodPost, body, organizationID))

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s; want %d", response.Code, response.Body.String(), http.StatusOK)
	}
	if len(authorizer.requests) != 4 {
		t.Fatalf("authorization calls = %d, want 4", len(authorizer.requests))
	}
	wantSubjects := []string{firstUserID, firstUserID, secondUserID, secondUserID}
	wantActions := []string{"compute.instances.read", "compute.instances.delete", "compute.instances.read", "compute.instances.delete"}
	for index, request := range authorizer.requests {
		if request.SubjectUserID != wantSubjects[index] || request.Action != wantActions[index] || request.Scope.OrganizationID != organizationID {
			t.Fatalf("authorization request %d = %+v", index, request)
		}
	}
	bodyText := response.Body.String()
	for _, expected := range []string{firstUserID, secondUserID, "matched_role_permission", "matched_custom_policy", "explicit_policy_deny"} {
		if !strings.Contains(bodyText, expected) {
			t.Fatalf("comparison response is missing %q: %s", expected, bodyText)
		}
	}
	if strings.Contains(bodyText, `"project_id"`) {
		t.Fatalf("organization comparison should omit project_id: %s", bodyText)
	}
}

func TestCompareEffectiveAccessRejectsDuplicateUsersAndInvalidScope(t *testing.T) {
	organizationID := "292906f7-d3f4-4a29-88a2-702663486162"
	userID := "6dd98f75-17cc-433a-9c3e-a50de12a7a4d"
	cases := []struct {
		name string
		body string
	}{
		{
			name: "same user twice",
			body: `{"subject_user_ids":["` + userID + `","` + userID + `"],"actions":["compute.instances.read"],"scope_type":"organization"}`,
		},
		{
			name: "project scope without project",
			body: `{"subject_user_ids":["` + userID + `","7dd98f75-17cc-433a-9c3e-a50de12a7a4d"],"actions":["compute.instances.read"],"scope_type":"project"}`,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: true}}
			response := httptest.NewRecorder()
			(policyHandlers{authorizer: authorizer}).compare(response, policyHandlerRequest(http.MethodPost, testCase.body, organizationID))
			if response.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, body=%s; want %d", response.Code, response.Body.String(), http.StatusBadRequest)
			}
			if len(authorizer.requests) != 0 {
				t.Fatalf("invalid comparison reached authorizer: %+v", authorizer.requests)
			}
		})
	}
}

func TestCompareRouteRequiresIAMReadPermissionAndEvaluatesBothUsers(t *testing.T) {
	organizationID := "292906f7-d3f4-4a29-88a2-702663486162"
	firstUserID := "6dd98f75-17cc-433a-9c3e-a50de12a7a4d"
	secondUserID := "7dd98f75-17cc-433a-9c3e-a50de12a7a4d"
	authorizer := &fakeIAMAuthorizer{decisions: []iam.Decision{
		{Allowed: true}, // Route permission for the caller.
		{Allowed: true, Reason: "matched_role_permission"},
		{Allowed: false, Reason: "no_matching_role_or_policy"},
	}}
	router := NewRouter(RouterDeps{
		Logger:     testAuthorizationLogger(),
		DB:         fakeReadiness{},
		Version:    "test",
		Verifier:   fakeTokenVerifier{},
		Users:      fakeUserSynchronizer{},
		Authorizer: authorizer,
	})
	body := `{"subject_user_ids":["` + firstUserID + `","` + secondUserID + `"],"actions":["compute.instances.read"],"scope_type":"organization"}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/organizations/"+organizationID+"/iam/compare", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer valid-test-token")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s; want %d", response.Code, response.Body.String(), http.StatusOK)
	}
	if len(authorizer.requests) != 3 {
		t.Fatalf("authorization calls = %d, want 3", len(authorizer.requests))
	}
	if authorizer.requests[0].SubjectUserID != testUserID || authorizer.requests[0].Action != "iam.policies.read" {
		t.Fatalf("route permission check = %+v", authorizer.requests[0])
	}
	if authorizer.requests[1].SubjectUserID != firstUserID || authorizer.requests[2].SubjectUserID != secondUserID {
		t.Fatalf("comparison subjects were not evaluated in order: %+v", authorizer.requests)
	}
}

func TestCompareEffectiveAccessRejectsMoreThanOneHundredActions(t *testing.T) {
	organizationID := "292906f7-d3f4-4a29-88a2-702663486162"
	firstUserID := "6dd98f75-17cc-433a-9c3e-a50de12a7a4d"
	secondUserID := "7dd98f75-17cc-433a-9c3e-a50de12a7a4d"
	actions := strings.TrimSuffix(strings.Repeat(`"compute.instances.read",`, 100), ",") + `,"compute.instances.delete"`
	body := `{"subject_user_ids":["` + firstUserID + `","` + secondUserID + `"],"actions":[` + actions + `],"scope_type":"organization"}`
	authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: true}}
	response := httptest.NewRecorder()
	(policyHandlers{authorizer: authorizer}).compare(response, policyHandlerRequest(http.MethodPost, body, organizationID))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body=%s; want %d", response.Code, response.Body.String(), http.StatusBadRequest)
	}
	if len(authorizer.requests) != 0 {
		t.Fatalf("oversized comparison reached authorizer: %d calls", len(authorizer.requests))
	}
}
