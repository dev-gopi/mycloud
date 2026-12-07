package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/iam"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
)

const testProjectRouteID = "4aaf9c37-0f76-4b74-9ea2-0c34d5edc62a"

type fakeProjectMembershipApplication struct {
	listResult tenancy.Page[tenancy.ProjectMember]
	member     tenancy.ProjectMember
	listErr    error
	addErr     error
	roleErr    error
	statusErr  error
	calls      []string
	lastArgs   []string
}

func (f *fakeProjectMembershipApplication) List(_ context.Context, actorID, orgID, projectID string, pageSize int, pageToken string) (tenancy.Page[tenancy.ProjectMember], error) {
	f.calls = append(f.calls, "list")
	f.lastArgs = []string{actorID, orgID, projectID, pageToken}
	return f.listResult, f.listErr
}
func (f *fakeProjectMembershipApplication) Add(_ context.Context, actorID, orgID, projectID, memberID, role string) (tenancy.ProjectMember, error) {
	f.calls = append(f.calls, "add")
	f.lastArgs = []string{actorID, orgID, projectID, memberID, role}
	return f.member, f.addErr
}
func (f *fakeProjectMembershipApplication) ChangeRole(_ context.Context, actorID, orgID, projectID, memberID, role string) (tenancy.ProjectMember, error) {
	f.calls = append(f.calls, "change-role")
	f.lastArgs = []string{actorID, orgID, projectID, memberID, role}
	return f.member, f.roleErr
}
func (f *fakeProjectMembershipApplication) Suspend(_ context.Context, actorID, orgID, projectID, memberID string) (tenancy.ProjectMember, error) {
	f.calls = append(f.calls, "suspend")
	f.lastArgs = []string{actorID, orgID, projectID, memberID}
	return f.member, f.statusErr
}
func (f *fakeProjectMembershipApplication) Reactivate(_ context.Context, actorID, orgID, projectID, memberID string) (tenancy.ProjectMember, error) {
	f.calls = append(f.calls, "reactivate")
	f.lastArgs = []string{actorID, orgID, projectID, memberID}
	return f.member, f.statusErr
}
func (f *fakeProjectMembershipApplication) Remove(_ context.Context, actorID, orgID, projectID, memberID string) (tenancy.ProjectMember, error) {
	f.calls = append(f.calls, "remove")
	f.lastArgs = []string{actorID, orgID, projectID, memberID}
	return f.member, f.statusErr
}

func newProjectMembershipTestRouter(service tenancy.ProjectMembershipApplication, authorizer iam.Authorizer) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewRouter(RouterDeps{
		Logger:                   logger,
		DB:                       fakeReadiness{},
		Version:                  "test",
		Verifier:                 fakeTokenVerifier{},
		Users:                    fakeUserSynchronizer{},
		TenancyService:           fakeTenancyService{},
		Authorizer:               authorizer,
		ProjectMembershipService: service,
	})
}

func projectMembershipRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer valid-test-token")
	return req
}

func TestProjectMemberListRequiresAuthentication(t *testing.T) {
	router := newProjectMembershipTestRouter(&fakeProjectMembershipApplication{}, allowIAMAuthorizer())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/projects/"+testProjectRouteID+"/members", nil)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusUnauthorized)
	}
}

func TestProjectMemberListReturnsPage(t *testing.T) {
	service := &fakeProjectMembershipApplication{listResult: tenancy.Page[tenancy.ProjectMember]{Items: []tenancy.ProjectMember{{
		UserID: testUserID, Email: "member@example.com", Status: "active", Roles: []string{"developer"}, JoinedAt: time.Now().UTC(),
	}}}}
	router := newProjectMembershipTestRouter(service, allowIAMAuthorizer())
	res := httptest.NewRecorder()
	router.ServeHTTP(res, projectMembershipRequest(http.MethodGet, "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/projects/"+testProjectRouteID+"/members", ""))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s; want %d", res.Code, res.Body.String(), http.StatusOK)
	}
	if !strings.Contains(res.Body.String(), `"roles":["developer"]`) || len(service.calls) != 1 || service.calls[0] != "list" {
		t.Fatalf("unexpected member list response/calls: %s %#v", res.Body.String(), service.calls)
	}
}

func TestProjectMemberAddValidatesRequestAndReturnsCreated(t *testing.T) {
	service := &fakeProjectMembershipApplication{member: tenancy.ProjectMember{UserID: testUserID, Status: "active", Roles: []string{"developer"}}}
	router := newProjectMembershipTestRouter(service, allowIAMAuthorizer())
	base := "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/projects/" + testProjectRouteID + "/members"

	badID := httptest.NewRecorder()
	router.ServeHTTP(badID, projectMembershipRequest(http.MethodPost, base, `{"user_id":"bad-id","role_key":"developer"}`))
	if badID.Code != http.StatusBadRequest {
		t.Fatalf("invalid user_id status = %d, want %d", badID.Code, http.StatusBadRequest)
	}
	unknownField := httptest.NewRecorder()
	router.ServeHTTP(unknownField, projectMembershipRequest(http.MethodPost, base, `{"user_id":"f1a9c44a-bd09-4c31-b58d-809ac6c55c5b","role_key":"developer","is_admin":true}`))
	if unknownField.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d, want %d", unknownField.Code, http.StatusBadRequest)
	}
	if len(service.calls) != 0 {
		t.Fatalf("service should not be called for invalid input: %#v", service.calls)
	}

	res := httptest.NewRecorder()
	router.ServeHTTP(res, projectMembershipRequest(http.MethodPost, base, `{"user_id":"f1a9c44a-bd09-4c31-b58d-809ac6c55c5b","role_key":"developer"}`))
	if res.Code != http.StatusCreated {
		t.Fatalf("status = %d, body=%s; want %d", res.Code, res.Body.String(), http.StatusCreated)
	}
	if len(service.calls) != 1 || service.calls[0] != "add" || len(service.lastArgs) != 5 || service.lastArgs[4] != "developer" {
		t.Fatalf("unexpected service call: calls=%#v args=%#v", service.calls, service.lastArgs)
	}
}

func TestProjectMemberRoleRouteChecksBothScopeAndTarget(t *testing.T) {
	service := &fakeProjectMembershipApplication{member: tenancy.ProjectMember{UserID: testUserID, Status: "active", Roles: []string{"viewer"}}}
	authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: true}}
	router := newProjectMembershipTestRouter(service, authorizer)
	path := "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/projects/" + testProjectRouteID + "/members/" + testUserID + "/role"
	res := httptest.NewRecorder()
	router.ServeHTTP(res, projectMembershipRequest(http.MethodPatch, path, `{"role_key":"viewer"}`))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s; want %d", res.Code, res.Body.String(), http.StatusOK)
	}
	if len(authorizer.requests) != 1 || authorizer.requests[0].Action != "iam.role_bindings.manage" || authorizer.requests[0].Scope.Type != iam.ScopeProject {
		t.Fatalf("unexpected authorization requests: %+v", authorizer.requests)
	}
	if len(service.calls) != 1 || service.calls[0] != "change-role" {
		t.Fatalf("unexpected service calls: %#v", service.calls)
	}
}

func TestProjectMemberMutationRequiresAuthorization(t *testing.T) {
	service := &fakeProjectMembershipApplication{}
	authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: false}}
	router := newProjectMembershipTestRouter(service, authorizer)
	path := "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/projects/" + testProjectRouteID + "/members"
	res := httptest.NewRecorder()
	router.ServeHTTP(res, projectMembershipRequest(http.MethodGet, path, ""))
	if res.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d; body=%s", res.Code, http.StatusForbidden, res.Body.String())
	}
	if len(service.calls) != 0 {
		t.Fatalf("unauthorized request reached the service: %#v", service.calls)
	}
}
