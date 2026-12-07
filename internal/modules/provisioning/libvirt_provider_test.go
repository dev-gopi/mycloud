package provisioning

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestLibvirtAgentConfigValidation(t *testing.T) {
	cfg := LibvirtAgentConfig{Enabled: true, AgentURL: "https://agent.example.internal", Region: "local-1", CAFile: "/tmp/ca.crt", ClientCertFile: "/tmp/client.crt", ClientKeyFile: "/tmp/client.key", Timeout: 30 * time.Second}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	cfg.AgentURL = "http://agent.example.internal"
	if err := cfg.Validate(); err == nil {
		t.Fatal("non-HTTPS host agent endpoint must be rejected")
	}
	cfg.AgentURL = "https://user:secret@agent.example.internal"
	if err := cfg.Validate(); err == nil {
		t.Fatal("userinfo in host agent URL must be rejected")
	}
}

func TestLibvirtProviderRejectsWrongRegion(t *testing.T) {
	provider := &LibvirtProvider{endpoint: "https://agent.example.internal", region: "local-1", client: &http.Client{}}
	job := sampleProvisioningJob()
	job.Payload.Provider = "libvirt"
	job.Payload.Region = "another-region"
	if err := provider.validateJob(job, "provision"); err == nil {
		t.Fatal("provider must reject a resource routed to a different region")
	}
	job.Payload.Region = "local-1"
	job.Payload.Quantity = 2
	if err := provider.validateJob(job, "provision"); err == nil {
		t.Fatal("provider must reject quantity greater than one")
	}
}

func sampleProvisioningJob() Job {
	const jobID = "11111111-1111-4111-8111-111111111111"
	return Job{ID: jobID, OrganizationID: "22222222-2222-4222-8222-222222222222", ProjectID: "33333333-3333-4333-8333-333333333333", ResourceID: "44444444-4444-4444-8444-444444444444", Operation: "provision", AttemptCount: 1, IdempotencyKey: jobID, Payload: ResourcePayload{ResourceID: "44444444-4444-4444-8444-444444444444", OrganizationID: "22222222-2222-4222-8222-222222222222", ProjectID: "33333333-3333-4333-8333-333333333333", ResourceType: "compute.instance", ResourceKey: "compute.instances", Name: "test", Provider: "libvirt", Region: "local-1", Quantity: 1}}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestLibvirtProviderValidatesAgentExternalResourceID(t *testing.T) {
	job := sampleProvisioningJob()
	job.Payload.Provider = "libvirt"
	job.Payload.Region = "local-1"
	validID := "libvirt://mc-44444444444444448444444444444444"
	newProvider := func(body string) *LibvirtProvider {
		return &LibvirtProvider{
			endpoint: "https://agent.example.internal",
			region:   "local-1",
			client: &http.Client{Transport: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
				if request.Method != http.MethodPost || request.URL.Path != "/v1/provision" {
					t.Fatalf("unexpected host-agent request: %s %s", request.Method, request.URL.Path)
				}
				if request.Header.Get("Idempotency-Key") != job.ID {
					t.Fatalf("unexpected idempotency key %q", request.Header.Get("Idempotency-Key"))
				}
				_, _ = io.Copy(io.Discard, request.Body)
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
			})},
		}
	}
	provider := newProvider(`{"external_resource_id":"` + validID + `"}`)
	result, err := provider.Provision(context.Background(), job)
	if err != nil || result.ExternalResourceID != validID {
		t.Fatalf("valid host-agent ID rejected: result=%+v err=%v", result, err)
	}
	provider = newProvider(`{"external_resource_id":"qemu:///system"}`)
	if _, err := provider.Provision(context.Background(), job); err == nil || !IsPermanent(err) {
		t.Fatalf("invalid host-agent external ID must be permanent error, got %v", err)
	}
}
