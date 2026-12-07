package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dev-gopi/mycloud/internal/modules/audit"
	"github.com/dev-gopi/mycloud/internal/modules/iam"
)

const auditTestOrgID = "292906f7-d3f4-4a29-88a2-702663486162"

type fakeAuditApplication struct {
	page    audit.Page
	err     error
	called  bool
	actorID string
	orgID   string
	filters audit.Filters
}

func (f *fakeAuditApplication) ListOrganizationEvents(_ context.Context, actorID, orgID string, filters audit.Filters) (audit.Page, error) {
	f.called, f.actorID, f.orgID, f.filters = true, actorID, orgID, filters
	return f.page, f.err
}

func newAuditTestRouter(service audit.Application, authorizer iam.Authorizer) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewRouter(RouterDeps{
		Logger:         logger,
		DB:             fakeReadiness{},
		Version:        "test",
		Verifier:       fakeTokenVerifier{},
		Users:          fakeUserSynchronizer{},
		TenancyService: fakeTenancyService{},
		Authorizer:     authorizer,
		AuditService:   service,
	})
}

func TestAuditHistoryRequiresIAMPermission(t *testing.T) {
	service := &fakeAuditApplication{}
	authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: false}}
	router := newAuditTestRouter(service, authorizer)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/organizations/"+auditTestOrgID+"/audit-events", nil)
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d; body=%s", res.Code, http.StatusForbidden, res.Body.String())
	}
	if service.called {
		t.Fatal("audit service must not be called when the IAM permission is denied")
	}
	if len(authorizer.requests) != 1 || authorizer.requests[0].Action != "audit.events.read" {
		t.Fatalf("unexpected IAM requests: %+v", authorizer.requests)
	}
}

func TestAuditHistoryPassesValidatedFilters(t *testing.T) {
	service := &fakeAuditApplication{page: audit.Page{Items: []audit.Event{}}}
	authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: true}}
	router := newAuditTestRouter(service, authorizer)
	path := "/api/v1/organizations/" + auditTestOrgID + "/audit-events?page_size=25&action=organization.created&from=2026-12-01T00%3A00%3A00Z"
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", res.Code, http.StatusOK, res.Body.String())
	}
	if !service.called || service.orgID != auditTestOrgID || service.filters.PageSize != 25 || service.filters.Action != "organization.created" || service.filters.From == nil {
		t.Fatalf("unexpected audit service call: %+v", service)
	}
	if !strings.Contains(res.Body.String(), `"items":[]`) {
		t.Fatalf("unexpected audit response: %s", res.Body.String())
	}
}

func TestAuditHistoryRejectsInvalidTimestamp(t *testing.T) {
	service := &fakeAuditApplication{}
	router := newAuditTestRouter(service, allowIAMAuthorizer())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/organizations/"+auditTestOrgID+"/audit-events?from=yesterday", nil)
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", res.Code, http.StatusBadRequest, res.Body.String())
	}
	if service.called {
		t.Fatal("audit service must not be called with an invalid timestamp")
	}
}

func TestAuditHistoryMapsInvalidCursorToBadRequest(t *testing.T) {
	service := &fakeAuditApplication{err: audit.ErrInvalidFilter}
	router := newAuditTestRouter(service, allowIAMAuthorizer())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/organizations/"+auditTestOrgID+"/audit-events?page_token=invalid", nil)
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", res.Code, http.StatusBadRequest, res.Body.String())
	}
}

func TestAuditHistoryHidesInternalServiceFailure(t *testing.T) {
	service := &fakeAuditApplication{err: errors.New("database connection string leaked")}
	router := newAuditTestRouter(service, allowIAMAuthorizer())
	req := httptest.NewRequest(http.MethodGet, "/api/v1/organizations/"+auditTestOrgID+"/audit-events", nil)
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusInternalServerError || strings.Contains(res.Body.String(), "database connection string") {
		t.Fatalf("unexpected internal error response: status=%d body=%s", res.Code, res.Body.String())
	}
}
