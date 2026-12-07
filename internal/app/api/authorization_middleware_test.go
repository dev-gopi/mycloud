package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dev-gopi/mycloud/internal/modules/iam"
	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/go-chi/chi/v5"
)

type fakeIAMAuthorizer struct {
	decision  iam.Decision
	decisions []iam.Decision
	err       error
	requests  []iam.AuthorizationRequest
}

func (f *fakeIAMAuthorizer) Authorize(_ context.Context, request iam.AuthorizationRequest) (iam.Decision, error) {
	f.requests = append(f.requests, request)
	if len(f.decisions) >= len(f.requests) {
		return f.decisions[len(f.requests)-1], f.err
	}
	return f.decision, f.err
}

func allowIAMAuthorizer() iam.Authorizer {
	return &fakeIAMAuthorizer{decision: iam.Decision{Allowed: true}}
}

func testAuthorizationLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestOrganizationPermissionMiddlewareFailsClosedWhenAuthorizerMissing(t *testing.T) {
	user := identity.User{ID: testUserID, Status: "active"}
	handler := requireOrganizationPermission(testAuthorizationLogger(), nil, "organizations.read")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "/organizations/292906f7-d3f4-4a29-88a2-702663486162", nil)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("organizationID", "292906f7-d3f4-4a29-88a2-702663486162")
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx)
	req = req.WithContext(identity.WithAuthenticatedUser(ctx, user))
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusServiceUnavailable)
	}
}

func TestAuthorizationUnavailableFailsClosed(t *testing.T) {
	authorizer := &fakeIAMAuthorizer{err: errors.New("database unavailable")}
	request := iam.AuthorizationRequest{
		SubjectUserID: testUserID,
		Action:        "organizations.read",
		Scope:         iam.Scope{Type: iam.ScopeOrganization, OrganizationID: "292906f7-d3f4-4a29-88a2-702663486162"},
	}
	res := httptest.NewRecorder()
	authorizeRequest(res, httptest.NewRequest(http.MethodGet, "/", nil), testAuthorizationLogger(), authorizer, request, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusServiceUnavailable)
	}
}

func TestAuthorizationDeniedReturnsForbidden(t *testing.T) {
	authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: false}}
	request := iam.AuthorizationRequest{
		SubjectUserID: testUserID,
		Action:        "organizations.members.manage",
		Scope:         iam.Scope{Type: iam.ScopeOrganization, OrganizationID: "292906f7-d3f4-4a29-88a2-702663486162"},
	}
	res := httptest.NewRecorder()
	authorizeRequest(res, httptest.NewRequest(http.MethodPost, "/", nil), testAuthorizationLogger(), authorizer, request, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	if res.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusForbidden)
	}
}

func TestOrganizationMembersRouteEnforcesIAMDecision(t *testing.T) {
	logger := testAuthorizationLogger()
	service := fakeMembershipApplication{}
	authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: false}}
	router := NewRouter(RouterDeps{
		Logger:            logger,
		DB:                fakeReadiness{},
		Version:           "test",
		Verifier:          fakeTokenVerifier{},
		Users:             fakeUserSynchronizer{},
		TenancyService:    fakeTenancyService{},
		MembershipService: service,
		Authorizer:        authorizer,
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/members", nil)
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d; body=%s", res.Code, http.StatusForbidden, res.Body.String())
	}
	if len(authorizer.requests) != 1 || authorizer.requests[0].Action != "organizations.members.read" {
		t.Fatalf("authorization requests = %+v, want organizations.members.read", authorizer.requests)
	}
}

func TestOrganizationMembersRouteReturnsUnavailableWhenIAMMissing(t *testing.T) {
	logger := testAuthorizationLogger()
	router := NewRouter(RouterDeps{
		Logger:            logger,
		DB:                fakeReadiness{},
		Version:           "test",
		Verifier:          fakeTokenVerifier{},
		Users:             fakeUserSynchronizer{},
		TenancyService:    fakeTenancyService{},
		MembershipService: fakeMembershipApplication{},
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/members", nil)
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d; body=%s", res.Code, http.StatusServiceUnavailable, res.Body.String())
	}
}

func TestProjectPermissionMiddlewareIncludesOrganizationScope(t *testing.T) {
	organizationID := "292906f7-d3f4-4a29-88a2-702663486162"
	projectID := "a5306326-8ea0-4463-be50-df663301e025"
	user := identity.User{ID: testUserID, Status: "active"}
	authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: true}}
	handler := requireProjectPermission(testAuthorizationLogger(), authorizer, "quotas.read")(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}),
	)
	req := httptest.NewRequest(http.MethodGet, "/organizations/"+organizationID+"/projects/"+projectID, nil)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("organizationID", organizationID)
	routeCtx.URLParams.Add("projectID", projectID)
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx)
	req = req.WithContext(identity.WithAuthenticatedUser(ctx, user))
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)

	if res.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body=%s; want %d", res.Code, res.Body.String(), http.StatusNoContent)
	}
	if len(authorizer.requests) != 1 {
		t.Fatalf("authorization requests = %+v, want exactly one request", authorizer.requests)
	}
	got := authorizer.requests[0]
	if got.Scope.OrganizationID != organizationID || got.Scope.ProjectID != projectID || got.Action != "quotas.read" {
		t.Fatalf("authorization scope = %+v, want organization=%s project=%s action=quotas.read", got.Scope, organizationID, projectID)
	}
}

func TestOrganizationPermissionFallbackCannotBypassExplicitDeny(t *testing.T) {
	organizationID := "292906f7-d3f4-4a29-88a2-702663486162"
	user := identity.User{ID: testUserID, Status: "active"}
	authorizer := &fakeIAMAuthorizer{decisions: []iam.Decision{
		{Allowed: false, Reason: "explicit_policy_deny"},
		{Allowed: true, Reason: "matched_role_permission"},
	}}
	handler := requireOrganizationPermissionOrPermission(testAuthorizationLogger(), authorizer, "usage.read", "quotas.manage")(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }),
	)
	req := httptest.NewRequest(http.MethodGet, "/organizations/"+organizationID+"/usage", nil)
	routeCtx := chi.NewRouteContext()
	routeCtx.URLParams.Add("organizationID", organizationID)
	ctx := context.WithValue(req.Context(), chi.RouteCtxKey, routeCtx)
	req = req.WithContext(identity.WithAuthenticatedUser(ctx, user))
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)

	if res.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d; body=%s", res.Code, http.StatusForbidden, res.Body.String())
	}
	if len(authorizer.requests) != 1 {
		t.Fatalf("authorization checks = %d, want 1; explicit Deny must stop fallback", len(authorizer.requests))
	}
}
