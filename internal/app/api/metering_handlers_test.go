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

	"github.com/dev-gopi/mycloud/internal/modules/iam"
	"github.com/dev-gopi/mycloud/internal/modules/metering"
)

type fakeMeteringApplication struct {
	event          metering.UsageEvent
	hourlyUsage    metering.HourlyUsage
	reconcile      []metering.ReconciliationItem
	ingestErr      error
	hourlyErr      error
	reconcileErr   error
	ingestCalls    int
	hourlyCalls    int
	reconcileCalls int
	lastUserID     string
	lastOrgID      string
	lastProjectID  string
	lastInput      metering.EventInput
	lastMetricKey  string
	lastFrom       time.Time
	lastTo         time.Time
}

func (f *fakeMeteringApplication) Ingest(_ context.Context, userID, organizationID, projectID string, input metering.EventInput) (metering.UsageEvent, error) {
	f.ingestCalls++
	f.lastUserID, f.lastOrgID, f.lastProjectID, f.lastInput = userID, organizationID, projectID, input
	return f.event, f.ingestErr
}

func (f *fakeMeteringApplication) Hourly(_ context.Context, userID, organizationID, projectID, metricKey string, from, to time.Time) (metering.HourlyUsage, error) {
	f.hourlyCalls++
	f.lastUserID, f.lastOrgID, f.lastProjectID = userID, organizationID, projectID
	f.lastMetricKey, f.lastFrom, f.lastTo = metricKey, from, to
	return f.hourlyUsage, f.hourlyErr
}

func (f *fakeMeteringApplication) ReconcileProject(_ context.Context, userID, organizationID, projectID string) ([]metering.ReconciliationItem, error) {
	f.reconcileCalls++
	f.lastUserID, f.lastOrgID, f.lastProjectID = userID, organizationID, projectID
	return f.reconcile, f.reconcileErr
}

func newMeteringTestRouter(service *fakeMeteringApplication, authorizer iam.Authorizer) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewRouter(RouterDeps{
		Logger:          logger,
		DB:              fakeReadiness{},
		Version:         "test",
		Verifier:        fakeTokenVerifier{},
		Users:           fakeUserSynchronizer{},
		TenancyService:  fakeTenancyService{},
		Authorizer:      authorizer,
		MeteringService: service,
	})
}

func TestUsageEventIngestRequiresProjectUsageIngestPermission(t *testing.T) {
	service := &fakeMeteringApplication{event: metering.UsageEvent{ID: "event-1"}}
	denied := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: false}}
	router := newMeteringTestRouter(service, denied)
	body := `{"metric_key":"network.egress_bytes","source_id":"host-agent-0001","source_event_id":"event-0001","quantity":"1024","period_start":"2026-12-04T10:00:00Z","period_end":"2026-12-04T10:01:00Z"}`
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/projects/a5306326-8ea0-4463-be50-df663301e025/usage-events",
		strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusForbidden {
		t.Fatalf("status = %d body=%s; want %d", res.Code, res.Body.String(), http.StatusForbidden)
	}
	if service.ingestCalls != 0 {
		t.Fatalf("metering service called %d times after denied authorization", service.ingestCalls)
	}
	if len(denied.requests) != 1 || denied.requests[0].Action != "usage.ingest" || denied.requests[0].Scope.Type != iam.ScopeProject {
		t.Fatalf("authorization requests = %+v; want project usage.ingest", denied.requests)
	}
}

func TestUsageEventIngestReturnsCreatedAndUsesAuthenticatedScope(t *testing.T) {
	service := &fakeMeteringApplication{event: metering.UsageEvent{ID: "event-1"}}
	authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: true}}
	router := newMeteringTestRouter(service, authorizer)
	body := `{"metric_key":"network.egress_bytes","source_id":"host-agent-0001","source_event_id":"event-0001","quantity":"1024","period_start":"2026-12-04T10:00:00Z","period_end":"2026-12-04T10:01:00Z","metadata":{"agent":"node","sequence":7}}`
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/projects/a5306326-8ea0-4463-be50-df663301e025/usage-events",
		strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s; want %d", res.Code, res.Body.String(), http.StatusCreated)
	}
	if service.ingestCalls != 1 || service.lastUserID != testUserID || service.lastOrgID != "292906f7-d3f4-4a29-88a2-702663486162" || service.lastProjectID != "a5306326-8ea0-4463-be50-df663301e025" {
		t.Fatalf("unexpected metering ingest invocation: %+v", service)
	}
	if service.lastInput.Quantity != "1024" || service.lastInput.MetricKey != "network.egress_bytes" {
		t.Fatalf("unexpected event input: %+v", service.lastInput)
	}
	if string(service.lastInput.Metadata) != `{"agent":"node","sequence":7}` {
		t.Fatalf("metadata was not decoded as a JSON object: %s", service.lastInput.Metadata)
	}
}

func TestHourlyMeteringRequiresUsageReadPermission(t *testing.T) {
	service := &fakeMeteringApplication{}
	authorizer := &fakeIAMAuthorizer{decision: iam.Decision{Allowed: false}}
	router := newMeteringTestRouter(service, authorizer)
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/projects/a5306326-8ea0-4463-be50-df663301e025/metering/hourly?metric_key=network.egress_bytes&from=2026-12-04T10:00:00Z&to=2026-12-04T11:00:00Z", nil)
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusForbidden || service.hourlyCalls != 0 {
		t.Fatalf("status=%d calls=%d body=%s; want forbidden and no service call", res.Code, service.hourlyCalls, res.Body.String())
	}
	if len(authorizer.requests) != 1 || authorizer.requests[0].Action != "usage.read" {
		t.Fatalf("authorization requests = %+v; want usage.read", authorizer.requests)
	}
}

func TestHourlyMeteringPassesQueryRange(t *testing.T) {
	service := &fakeMeteringApplication{hourlyUsage: metering.HourlyUsage{MetricKey: "network.egress_bytes", Unit: "byte"}}
	router := newMeteringTestRouter(service, allowIAMAuthorizer())
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/projects/a5306326-8ea0-4463-be50-df663301e025/metering/hourly?metric_key=network.egress_bytes&from=2026-12-04T10:00:00Z&to=2026-12-04T11:00:00Z", nil)
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusOK || service.hourlyCalls != 1 {
		t.Fatalf("status=%d calls=%d body=%s; want 200 and one call", res.Code, service.hourlyCalls, res.Body.String())
	}
	if service.lastMetricKey != "network.egress_bytes" || !service.lastFrom.Equal(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)) || !service.lastTo.Equal(time.Date(2026, 12, 4, 11, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected hourly query: metric=%q from=%s to=%s", service.lastMetricKey, service.lastFrom, service.lastTo)
	}
}

func TestMeteringErrorMappingDoesNotExposeDatabaseDetails(t *testing.T) {
	service := &fakeMeteringApplication{ingestErr: errors.New("sensitive database detail")}
	router := newMeteringTestRouter(service, allowIAMAuthorizer())
	body := `{"metric_key":"network.egress_bytes","source_id":"host-agent-0001","source_event_id":"event-0001","quantity":"1024","period_start":"2026-12-04T10:00:00Z","period_end":"2026-12-04T10:01:00Z"}`
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/organizations/292906f7-d3f4-4a29-88a2-702663486162/projects/a5306326-8ea0-4463-be50-df663301e025/usage-events",
		strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer valid-test-token")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusInternalServerError || strings.Contains(res.Body.String(), "sensitive database detail") {
		t.Fatalf("unexpected error response: status=%d body=%s", res.Code, res.Body.String())
	}
}
