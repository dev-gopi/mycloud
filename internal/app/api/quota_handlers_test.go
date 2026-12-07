package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dev-gopi/mycloud/internal/modules/iam"
	"github.com/dev-gopi/mycloud/internal/modules/quotas"
)

type fakeQuotaApplication struct {
	views      []quotas.QuotaView
	setView    quotas.QuotaView
	listErr    error
	setErr     error
	listCalls  int
	setCalls   int
	lastOrgID  string
	lastProjID string
	lastKey    string
	lastLimit  int64
}

func (f *fakeQuotaApplication) List(_ context.Context, _, organizationID, projectID string) ([]quotas.QuotaView, error) {
	f.listCalls++
	f.lastOrgID, f.lastProjID = organizationID, projectID
	return f.views, f.listErr
}

func (f *fakeQuotaApplication) SetLimit(_ context.Context, _, organizationID, projectID, resourceKey string, hardLimit int64) (quotas.QuotaView, error) {
	f.setCalls++
	f.lastOrgID, f.lastProjID, f.lastKey, f.lastLimit = organizationID, projectID, resourceKey, hardLimit
	return f.setView, f.setErr
}

func newQuotaTestRouter(service *fakeQuotaApplication, authorizer iam.Authorizer) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewRouter(RouterDeps{
		Logger:         logger,
		DB:             fakeReadiness{},
		Version:        "test",
		Verifier:       fakeTokenVerifier{},
		Users:          fakeUserSynchronizer{},
		TenancyService: fakeTenancyService{},
		Authorizer:     authorizer,
		QuotaService:   service,
	})
}

func TestOrganizationQuotaListRequiresIAMPermission(t *testing.T) {
	service := &fakeQuotaApplication{views: []quotas.QuotaView{{ResourceKey: "compute.vcpu", Unit: "vCPU"}}}
	authorizer := &fakeIAMAuthorizer{decision: iamDeniedDecision()}
	router := newQuotaTestRouter(service, authorizer)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/quotas", nil)
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)

	if res.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body=%s; want %d", res.Code, res.Body.String(), http.StatusForbidden)
	}
	if service.listCalls != 0 {
		t.Fatalf("quota service called %d times after denied authorization", service.listCalls)
	}
	if len(authorizer.requests) != 1 || authorizer.requests[0].Action != "quotas.read" {
		t.Fatalf("authorization requests = %+v, want quotas.read", authorizer.requests)
	}
}

type projectQuotaAdminFallbackAuthorizer struct {
	requests []iam.AuthorizationRequest
}

func (f *projectQuotaAdminFallbackAuthorizer) Authorize(_ context.Context, request iam.AuthorizationRequest) (iam.Decision, error) {
	f.requests = append(f.requests, request)
	if request.Scope.Type == iam.ScopeOrganization && request.Action == "quotas.manage" {
		return iam.Decision{Allowed: true}, nil
	}
	return iam.Decision{Allowed: false}, nil
}

func TestOrganizationQuotaManagerCanReadProjectQuotaWithoutProjectRole(t *testing.T) {
	organizationID := "292906f7-d3f4-4a29-88a2-702663486162"
	projectID := "a5306326-8ea0-4463-be50-df663301e025"
	service := &fakeQuotaApplication{views: []quotas.QuotaView{{
		ResourceKey: "compute.vcpu", Unit: "vCPU", OrganizationLimit: int64Pointer(16),
		ProjectLimit: int64Pointer(8), EffectiveLimit: int64Pointer(8),
	}}}
	authorizer := &projectQuotaAdminFallbackAuthorizer{}
	router := newQuotaTestRouter(service, authorizer)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/organizations/"+organizationID+"/projects/"+projectID+"/quotas", nil)
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s; want %d", res.Code, res.Body.String(), http.StatusOK)
	}
	if service.listCalls != 1 || service.lastOrgID != organizationID || service.lastProjID != projectID {
		t.Fatalf("unexpected quota list call: %+v", service)
	}
	if len(authorizer.requests) != 2 {
		t.Fatalf("authorization requests = %+v, want project read followed by organization quota manage", authorizer.requests)
	}
	if authorizer.requests[0].Scope.Type != iam.ScopeProject || authorizer.requests[0].Action != "quotas.read" ||
		authorizer.requests[1].Scope.Type != iam.ScopeOrganization || authorizer.requests[1].Action != "quotas.manage" {
		t.Fatalf("unexpected authorization fallback sequence: %+v", authorizer.requests)
	}
}

func int64Pointer(value int64) *int64 { return &value }

func TestOrganizationQuotaManagerCanReadProjectUsageWithoutProjectRole(t *testing.T) {
	organizationID := "292906f7-d3f4-4a29-88a2-702663486162"
	projectID := "a5306326-8ea0-4463-be50-df663301e025"
	service := &fakeQuotaApplication{views: []quotas.QuotaView{{
		ResourceKey: "compute.vcpu", Unit: "vCPU", Allocated: int64Pointer(2), Reserved: int64Pointer(1),
	}}}
	authorizer := &projectQuotaAdminFallbackAuthorizer{}
	router := newQuotaTestRouter(service, authorizer)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/organizations/"+organizationID+"/projects/"+projectID+"/usage", nil)
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s; want %d", res.Code, res.Body.String(), http.StatusOK)
	}
	if service.listCalls != 1 || service.lastOrgID != organizationID || service.lastProjID != projectID {
		t.Fatalf("unexpected project usage list call: %+v", service)
	}
	if len(authorizer.requests) != 2 || authorizer.requests[0].Action != "usage.read" ||
		authorizer.requests[0].Scope.Type != iam.ScopeProject ||
		authorizer.requests[1].Action != "quotas.manage" ||
		authorizer.requests[1].Scope.Type != iam.ScopeOrganization {
		t.Fatalf("unexpected usage authorization fallback sequence: %+v", authorizer.requests)
	}
}

func TestOrganizationQuotaManagerCanReadOrganizationUsage(t *testing.T) {
	organizationID := "292906f7-d3f4-4a29-88a2-702663486162"
	service := &fakeQuotaApplication{views: []quotas.QuotaView{{
		ResourceKey: "compute.vcpu", Unit: "vCPU", Allocated: int64Pointer(2), Reserved: int64Pointer(1),
	}}}
	authorizer := &projectQuotaAdminFallbackAuthorizer{}
	router := newQuotaTestRouter(service, authorizer)

	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/organizations/"+organizationID+"/usage", nil)
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s; want %d", res.Code, res.Body.String(), http.StatusOK)
	}
	if service.listCalls != 1 || service.lastOrgID != organizationID || service.lastProjID != "" {
		t.Fatalf("unexpected organization usage list call: %+v", service)
	}
	if len(authorizer.requests) != 2 || authorizer.requests[0].Action != "usage.read" ||
		authorizer.requests[1].Action != "quotas.manage" ||
		authorizer.requests[1].Scope.Type != iam.ScopeOrganization {
		t.Fatalf("authorization requests = %+v, want usage.read then quotas.manage", authorizer.requests)
	}
}

func TestOrganizationQuotaLimitUpdate(t *testing.T) {
	orgID := "292906f7-d3f4-4a29-88a2-702663486162"
	service := &fakeQuotaApplication{setView: quotas.QuotaView{ResourceKey: "compute.vcpu", Unit: "vCPU"}}
	authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: true}}
	router := newQuotaTestRouter(service, authorizer)

	req := httptest.NewRequest(http.MethodPut,
		"/api/v1/organizations/"+orgID+"/quotas/compute.vcpu", strings.NewReader(`{"hard_limit":32}`))
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s; want %d", res.Code, res.Body.String(), http.StatusOK)
	}
	if service.setCalls != 1 || service.lastOrgID != orgID || service.lastKey != "compute.vcpu" || service.lastLimit != 32 {
		t.Fatalf("unexpected quota update call: %+v", service)
	}
	if len(authorizer.requests) != 1 || authorizer.requests[0].Action != "quotas.manage" {
		t.Fatalf("authorization requests = %+v, want quotas.manage", authorizer.requests)
	}
}

func TestOrganizationQuotaLimitRejectsNegativeValue(t *testing.T) {
	service := &fakeQuotaApplication{}
	authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: true}}
	router := newQuotaTestRouter(service, authorizer)

	req := httptest.NewRequest(http.MethodPut,
		"/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/quotas/compute.vcpu", strings.NewReader(`{"hard_limit":-1}`))
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)

	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body=%s; want %d", res.Code, res.Body.String(), http.StatusBadRequest)
	}
	if service.setCalls != 0 {
		t.Fatalf("quota service called %d times for invalid limit", service.setCalls)
	}
}

func iamDeniedDecision() iam.Decision { return iam.Decision{Allowed: false} }
