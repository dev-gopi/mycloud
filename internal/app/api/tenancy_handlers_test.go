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

	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
	"github.com/dev-gopi/mycloud/internal/platform/authn"
)

const testUserID = "f1a9c44a-bd09-4c31-b58d-809ac6c55c5b"

type fakeTokenVerifier struct{}

func (fakeTokenVerifier) Verify(_ context.Context, token string) (authn.Principal, error) {
	if token != "valid-test-token" {
		return authn.Principal{}, context.Canceled
	}
	return authn.Principal{Issuer: "https://issuer.example", Subject: "subject-123"}, nil
}

type fakeUserSynchronizer struct{}

func (fakeUserSynchronizer) SyncAuthenticatedUser(_ context.Context, profile identity.Profile) (identity.User, error) {
	if profile.Subject != "subject-123" {
		return identity.User{}, context.Canceled
	}
	return identity.User{ID: testUserID, Email: "member@example.com", EmailVerified: true, Status: "active"}, nil
}

type fakeTenancyService struct{}

func (fakeTenancyService) CreateOrganization(_ context.Context, userID, name, slug string) (tenancy.Organization, error) {
	if userID != testUserID {
		return tenancy.Organization{}, tenancy.ErrForbidden
	}
	return tenancy.Organization{
		ID: "a1a9c44a-bd09-4c31-b58d-809ac6c55c5b", Name: name, Slug: slug,
		Status: "active", CreatedAt: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC),
	}, nil
}

func (fakeTenancyService) ListOrganizations(context.Context, string, int, string) (tenancy.Page[tenancy.Organization], error) {
	return tenancy.Page[tenancy.Organization]{Items: []tenancy.Organization{}}, nil
}

func (fakeTenancyService) GetOrganization(context.Context, string, string) (tenancy.Organization, error) {
	return tenancy.Organization{}, tenancy.ErrNotFound
}

func (fakeTenancyService) CreateProject(context.Context, string, string, string, string) (tenancy.Project, error) {
	return tenancy.Project{}, tenancy.ErrForbidden
}

func (fakeTenancyService) ListProjects(context.Context, string, string, int, string) (tenancy.Page[tenancy.Project], error) {
	return tenancy.Page[tenancy.Project]{Items: []tenancy.Project{}}, nil
}

func (fakeTenancyService) GetProject(context.Context, string, string) (tenancy.Project, error) {
	return tenancy.Project{}, tenancy.ErrNotFound
}

func newTenancyTestRouter() http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewRouter(RouterDeps{
		Logger:         logger,
		DB:             fakeReadiness{},
		Version:        "test",
		Verifier:       fakeTokenVerifier{},
		Users:          fakeUserSynchronizer{},
		TenancyService: fakeTenancyService{},
		Authorizer:     allowIAMAuthorizer(),
	})
}

func TestCreateOrganizationRequiresAuthentication(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/organizations", strings.NewReader(`{"name":"Test Org","slug":"test-org"}`))
	res := httptest.NewRecorder()
	newTenancyTestRouter().ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusUnauthorized)
	}
}

func TestCreateOrganizationReturnsCreatedResource(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/organizations", strings.NewReader(`{"name":"Test Org","slug":"test-org"}`))
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	newTenancyTestRouter().ServeHTTP(res, req)
	if res.Code != http.StatusCreated {
		t.Fatalf("status = %d, body=%s; want %d", res.Code, res.Body.String(), http.StatusCreated)
	}
	if !strings.Contains(res.Body.String(), `"slug":"test-org"`) {
		t.Fatalf("response body missing organization slug: %s", res.Body.String())
	}
}

func TestCreateOrganizationRejectsUnknownJSONFields(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/organizations", strings.NewReader(`{"name":"Test Org","slug":"test-org","owner":true}`))
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	newTenancyTestRouter().ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusBadRequest)
	}
}

func TestGetOrganizationRejectsMalformedID(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/organizations/not-a-uuid", nil)
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	newTenancyTestRouter().ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusBadRequest)
	}
}
