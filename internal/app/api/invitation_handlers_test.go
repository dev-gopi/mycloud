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
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/tenancy"
)

type fakeInvitationApplication struct {
	createResult tenancy.InvitationDispatch
	listResult   tenancy.Page[tenancy.Invitation]
	revokeResult tenancy.Invitation
	resendResult tenancy.InvitationDispatch
	acceptResult tenancy.InvitationAcceptance
	acceptErr    error
	createErr    error
}

func (f fakeInvitationApplication) Create(context.Context, string, string, string, string) (tenancy.InvitationDispatch, error) {
	return f.createResult, f.createErr
}
func (f fakeInvitationApplication) List(context.Context, string, string, int, string) (tenancy.Page[tenancy.Invitation], error) {
	return f.listResult, nil
}
func (f fakeInvitationApplication) Revoke(context.Context, string, string, string) (tenancy.Invitation, error) {
	return f.revokeResult, nil
}
func (f fakeInvitationApplication) Resend(context.Context, string, string, string) (tenancy.InvitationDispatch, error) {
	return f.resendResult, nil
}
func (f fakeInvitationApplication) Accept(context.Context, string, string, bool, string) (tenancy.InvitationAcceptance, error) {
	return f.acceptResult, f.acceptErr
}

func newInvitationTestRouter() http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewRouter(RouterDeps{
		Logger:         logger,
		DB:             fakeReadiness{},
		Version:        "test",
		Verifier:       fakeTokenVerifier{},
		Users:          fakeUserSynchronizer{},
		TenancyService: fakeTenancyService{},
		InvitationService: fakeInvitationApplication{
			createResult: tenancy.InvitationDispatch{
				Invitation: tenancy.Invitation{
					ID:             "a5306326-8ea0-4463-be50-df663301e025",
					OrganizationID: "292906f7-d3f4-4a29-88a2-702663486162",
					Email:          "member@example.com", RoleKey: "member", Status: "pending",
					ExpiresAt: time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
				},
				DeliveryStatus: "queued",
			},
		},
		Authorizer: allowIAMAuthorizer(),
	})
}

func TestCreateInvitationRequiresAuthentication(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/invitations", strings.NewReader(`{"email":"member@example.com","role_key":"member"}`))
	res := httptest.NewRecorder()
	newInvitationTestRouter().ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusUnauthorized)
	}
}

func TestCreateInvitationReturnsQueuedMetadata(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/invitations", strings.NewReader(`{"email":"member@example.com","role_key":"member"}`))
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	newInvitationTestRouter().ServeHTTP(res, req)
	if res.Code != http.StatusCreated {
		t.Fatalf("status = %d, body=%s; want %d", res.Code, res.Body.String(), http.StatusCreated)
	}
	if !strings.Contains(res.Body.String(), `"delivery_status":"queued"`) {
		t.Fatalf("response missing queued delivery status: %s", res.Body.String())
	}
	if strings.Contains(res.Body.String(), "token") || strings.Contains(res.Body.String(), "ciphertext") {
		t.Fatalf("response must not expose invitation secrets: %s", res.Body.String())
	}
}

func TestCreateInvitationRejectsUnknownFields(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/invitations", strings.NewReader(`{"email":"member@example.com","role_key":"member","owner":true}`))
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	newInvitationTestRouter().ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusBadRequest)
	}
}

func TestInvitationRoutesRejectMalformedIDs(t *testing.T) {
	cases := []struct{ method, path string }{
		{http.MethodGet, "/api/v1/organizations/not-a-uuid/invitations"},
		{http.MethodDelete, "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/invitations/not-a-uuid"},
		{http.MethodPost, "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/invitations/not-a-uuid/resend"},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("Authorization", "Bearer valid-test-token")
			res := httptest.NewRecorder()
			newInvitationTestRouter().ServeHTTP(res, req)
			if res.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want %d; body=%s", res.Code, http.StatusBadRequest, res.Body.String())
			}
		})
	}
}

func TestCreateInvitationRateLimitSetsRetryAfter(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service := fakeInvitationApplication{createErr: &tenancy.RateLimitError{RetryAfter: 45 * time.Second}}
	router := NewRouter(RouterDeps{
		Logger:            logger,
		DB:                fakeReadiness{},
		Version:           "test",
		Verifier:          fakeTokenVerifier{},
		Users:             fakeUserSynchronizer{},
		TenancyService:    fakeTenancyService{},
		InvitationService: service,
		Authorizer:        allowIAMAuthorizer(),
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/invitations", strings.NewReader(`{"email":"member@example.com","role_key":"member"}`))
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusTooManyRequests)
	}
	if got := res.Header().Get("Retry-After"); got != "45" {
		t.Fatalf("Retry-After = %q, want 45", got)
	}
	if !errors.Is(&tenancy.RateLimitError{RetryAfter: time.Second}, tenancy.ErrRateLimited) {
		t.Fatal("RateLimitError must unwrap to ErrRateLimited")
	}
}

func TestAcceptInvitationRequiresAuthentication(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/invitations/accept", strings.NewReader(`{"token":"some-token"}`))
	res := httptest.NewRecorder()
	newInvitationTestRouter().ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusUnauthorized)
	}
}

func TestAcceptInvitationRejectsUnknownFields(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/invitations/accept", strings.NewReader(`{"token":"abc","organization_id":"spoofed"}`))
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	newInvitationTestRouter().ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", res.Code, http.StatusBadRequest, res.Body.String())
	}
}

func TestAcceptInvitationReturnsAcceptedMembership(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	service := fakeInvitationApplication{acceptResult: tenancy.InvitationAcceptance{
		InvitationID:   "a5306326-8ea0-4463-be50-df663301e025",
		OrganizationID: "292906f7-d3f4-4a29-88a2-702663486162",
		Organization:   "Example Organization", Email: "member@example.com",
		RoleKey: "member", Membership: "active",
	}}
	router := NewRouter(RouterDeps{
		Logger:            logger,
		DB:                fakeReadiness{},
		Version:           "test",
		Verifier:          fakeTokenVerifier{},
		Users:             fakeUserSynchronizer{},
		TenancyService:    fakeTenancyService{},
		InvitationService: service,
		Authorizer:        allowIAMAuthorizer(),
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/invitations/accept", strings.NewReader(`{"token":"A-token-value"}`))
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s; want %d", res.Code, res.Body.String(), http.StatusOK)
	}
	if !strings.Contains(res.Body.String(), `"membership_status":"active"`) {
		t.Fatalf("response missing active membership: %s", res.Body.String())
	}
	if strings.Contains(res.Body.String(), "token_hash") || strings.Contains(res.Body.String(), "A-token-value") {
		t.Fatalf("response must not expose invitation token material: %s", res.Body.String())
	}
}
