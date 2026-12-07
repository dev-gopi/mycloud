package provisioning

import (
	"net/http"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/provisioning/contract"
)

func TestLibvirtAgentConfigSupportsDynamicPlacement(t *testing.T) {
	cfg := LibvirtAgentConfig{
		Enabled: true, DynamicPlacement: true,
		AgentURL: "https://legacy-host.internal:9443", Region: "local-1",
		CAFile:         "/run/mycloud/worker/ca.crt",
		ClientCertFile: "/run/mycloud/worker/client.crt",
		ClientKeyFile:  "/run/mycloud/worker/client.key",
		Timeout:        30 * time.Second,
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("dynamic placement config with a legacy delete fallback rejected: %v", err)
	}
	cfg.DynamicPlacement = false
	if err := cfg.Validate(); err != nil {
		t.Fatalf("static provider fallback configuration rejected: %v", err)
	}
	cfg.AgentURL = ""
	cfg.DynamicPlacement = true
	if err := cfg.Validate(); err == nil {
		t.Fatal("legacy static endpoint must remain configured for existing resource deletion")
	}
}

func TestValidatePlacementRejectsUnsafeTargets(t *testing.T) {
	valid := contract.Placement{
		HostID: "55555555-5555-4555-8555-555555555555",
		Region: "local-1", AgentURL: "https://host.internal:9443", ServerName: "host.internal",
	}
	if err := validatePlacement(valid); err != nil {
		t.Fatalf("valid placement rejected: %v", err)
	}
	cases := []contract.Placement{
		{HostID: "../../etc/passwd", Region: valid.Region, AgentURL: valid.AgentURL, ServerName: valid.ServerName},
		{HostID: valid.HostID, Region: valid.Region, AgentURL: "http://host.internal:9443", ServerName: valid.ServerName},
		{HostID: valid.HostID, Region: valid.Region, AgentURL: "https://user:pass@host.internal:9443", ServerName: valid.ServerName},
		{HostID: valid.HostID, Region: valid.Region, AgentURL: valid.AgentURL, ServerName: "host.internal/evil"},
	}
	for i, item := range cases {
		if err := validatePlacement(item); err == nil {
			t.Errorf("case %d: unsafe placement accepted", i)
		}
	}
}

func TestDynamicProviderRequiresPlacementForProvision(t *testing.T) {
	provider := &LibvirtProvider{
		endpoint:         "https://legacy-host.internal:9443",
		region:           "local-1",
		dynamicPlacement: true,
		client:           &http.Client{},
	}
	job := sampleProvisioningJob()
	job.Payload.Provider = "libvirt"
	job.Payload.Region = "local-1"
	if err := provider.validateJob(job, "provision"); err == nil {
		t.Fatal("dynamic placement must be required for new provisioning")
	}
	job.Placement = &contract.Placement{
		HostID: "55555555-5555-4555-8555-555555555555",
		Region: "local-1", AgentURL: "https://host.internal:9443", ServerName: "host.internal",
	}
	if err := provider.validateJob(job, "provision"); err != nil {
		t.Fatalf("valid dynamically placed job rejected: %v", err)
	}
}
