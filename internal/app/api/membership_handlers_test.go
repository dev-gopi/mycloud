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

	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
)

type fakeMembershipApplication struct {
	listResult   tenancy.Page[tenancy.OrganizationMember]
	memberResult tenancy.OrganizationMember
	listErr      error
	changeErr    error
	statusErr    error
}

func (f fakeMembershipApplication) List(context.Context, string, string, int, string) (tenancy.Page[tenancy.OrganizationMember], error) {
	return f.listResult, f.listErr
}
func (f fakeMembershipApplication) ChangeRole(context.Context, string, string, string, string) (tenancy.OrganizationMember, error) {
	return f.memberResult, f.changeErr
}
func (f fakeMembershipApplication) Suspend(context.Context, string, string, string) (tenancy.OrganizationMember, error) {
	return f.memberResult, f.statusErr
}
func (f fakeMembershipApplication) Reactivate(context.Context, string, string, string) (tenancy.OrganizationMember, error) {
	return f.memberResult, f.statusErr
}
func (f fakeMembershipApplication) Remove(context.Context, string, string, string) (tenancy.OrganizationMember, error) {
	return f.memberResult, f.statusErr
}

func newMembershipTestRouter(service tenancy.MembershipApplication) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewRouter(RouterDeps{
		Logger:            logger,
		DB:                fakeReadiness{},
		Version:           "test",
		Verifier:          fakeTokenVerifier{},
		Users:             fakeUserSynchronizer{},
		TenancyService:    fakeTenancyService{},
		MembershipService: service,
		Authorizer:        allowIAMAuthorizer(),
	})
}

func TestListOrganizationMembersRequiresAuthentication(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/members", nil)
	res := httptest.NewRecorder()
	newMembershipTestRouter(fakeMembershipApplication{}).ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusUnauthorized)
	}
}

func TestListOrganizationMembersReturnsPage(t *testing.T) {
	service := fakeMembershipApplication{listResult: tenancy.Page[tenancy.OrganizationMember]{Items: []tenancy.OrganizationMember{{
		UserID: testUserID, Email: "member@example.com", Status: "active", Roles: []string{"member"}, JoinedAt: time.Now().UTC(),
	}}}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/members", nil)
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	newMembershipTestRouter(service).ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s; want %d", res.Code, res.Body.String(), http.StatusOK)
	}
	if !strings.Contains(res.Body.String(), `"email":"member@example.com"`) {
		t.Fatalf("response missing member email: %s", res.Body.String())
	}
}

func TestChangeOrganizationMemberRoleRejectsUnknownFields(t *testing.T) {
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/members/a5306326-8ea0-4463-be50-df663301e025/role", strings.NewReader(`{"role_key":"member","owner":true}`))
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	newMembershipTestRouter(fakeMembershipApplication{}).ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", res.Code, http.StatusBadRequest, res.Body.String())
	}
}

func TestMembershipRoutesRejectMalformedIDs(t *testing.T) {
	cases := []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/organizations/not-a-uuid/members", ""},
		{http.MethodPatch, "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/members/not-a-uuid/role", `{"role_key":"member"}`},
		{http.MethodPost, "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/members/not-a-uuid/suspend", ""},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer valid-test-token")
			res := httptest.NewRecorder()
			newMembershipTestRouter(fakeMembershipApplication{}).ServeHTTP(res, req)
			if res.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d; body=%s", res.Code, http.StatusBadRequest, res.Body.String())
			}
		})
	}
}
