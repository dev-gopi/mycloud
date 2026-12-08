package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dev-gopi/mycloud/internal/modules/identity"
	"github.com/dev-gopi/mycloud/internal/modules/inventory"
	"github.com/go-chi/chi/v5"
)

const operationTestUserID = "292906f7-d3f4-4a29-88a2-702663486162"
const operationTestOrgID = "292906f7-d3f4-4a29-88a2-702663486162"
const operationTestProjectID = "a5306326-8ea0-4463-be50-df663301e025"
const operationTestID = "b5306326-8ea0-4463-be50-df663301e026"

type fakeOperationApplication struct {
	page      inventory.OperationPage
	operation inventory.Operation
	attempts  []inventory.OperationAttempt
	err       error
	filters   inventory.OperationFilters
	called    string
}

func (f *fakeOperationApplication) ListOperations(_ context.Context, _, _, _ string, filters inventory.OperationFilters) (inventory.OperationPage, error) {
	f.called, f.filters = "list", filters
	return f.page, f.err
}
func (f *fakeOperationApplication) GetOperation(context.Context, string, string, string, string) (inventory.Operation, error) {
	f.called = "get"
	return f.operation, f.err
}
func (f *fakeOperationApplication) ListOperationAttempts(context.Context, string, string, string, string) ([]inventory.OperationAttempt, error) {
	f.called = "attempts"
	return f.attempts, f.err
}
func (f *fakeOperationApplication) RetryOperation(context.Context, string, string, string, string) (inventory.Operation, error) {
	f.called = "retry"
	return f.operation, f.err
}

func operationRequest(method, path string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	ctx := chi.NewRouteContext()
	ctx.URLParams.Add("organizationID", operationTestOrgID)
	ctx.URLParams.Add("projectID", operationTestProjectID)
	ctx.URLParams.Add("operationID", operationTestID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, ctx))
	return req.WithContext(identity.WithAuthenticatedUser(req.Context(), identity.User{ID: operationTestUserID, Status: "active"}))
}

func TestOperationListAcceptsValidatedFilters(t *testing.T) {
	service := &fakeOperationApplication{page: inventory.OperationPage{Items: []inventory.Operation{}}}
	handler := operationHandlers{service: service}
	response := httptest.NewRecorder()
	handler.list(response, operationRequest(http.MethodGet, "/operations?status=dead_letter&page_size=25"))
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d, want %d; body=%s", response.Code, http.StatusOK, response.Body.String())
	}
	if service.called != "list" || service.filters.Status != "dead_letter" || service.filters.PageSize != 25 {
		t.Fatalf("unexpected service call: %+v", service)
	}
}

func TestOperationListRejectsInvalidPageSize(t *testing.T) {
	service := &fakeOperationApplication{}
	handler := operationHandlers{service: service}
	response := httptest.NewRecorder()
	handler.list(response, operationRequest(http.MethodGet, "/operations?page_size=101"))
	if response.Code != http.StatusBadRequest || service.called != "" {
		t.Fatalf("status=%d called=%q, want 400 without service call", response.Code, service.called)
	}
}

func TestOperationRetryMapsNonRetryableConflict(t *testing.T) {
	service := &fakeOperationApplication{err: inventory.ErrOperationNotRetryable}
	handler := operationHandlers{service: service}
	response := httptest.NewRecorder()
	handler.retry(response, operationRequest(http.MethodPost, "/operations/"+operationTestID+"/retry"))
	if response.Code != http.StatusConflict || service.called != "retry" {
		t.Fatalf("status=%d called=%q, want 409 after retry service call", response.Code, service.called)
	}
}

func TestOperationDetailHidesRepositoryErrors(t *testing.T) {
	service := &fakeOperationApplication{err: errors.New("sensitive database detail")}
	handler := operationHandlers{service: service}
	response := httptest.NewRecorder()
	handler.get(response, operationRequest(http.MethodGet, "/operations/"+operationTestID))
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status=%d, want 500", response.Code)
	}
	if response.Body.String() == "" || strings.Contains(response.Body.String(), "sensitive database detail") {
		t.Fatalf("internal error leaked: %s", response.Body.String())
	}
}
