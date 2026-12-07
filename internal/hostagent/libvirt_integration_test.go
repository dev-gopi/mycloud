package hostagent

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/provisioning/contract"
)

func TestLibvirtProvisionDeleteIntegration(t *testing.T) {
	if os.Getenv("MYCLOUD_LIBVIRT_TEST_ENABLED") != "true" {
		t.Skip("set MYCLOUD_LIBVIRT_TEST_ENABLED=true on a disposable libvirt host")
	}
	image := os.Getenv("HOST_AGENT_TEST_IMAGE")
	if image == "" {
		t.Fatal("HOST_AGENT_TEST_IMAGE is required")
	}
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	driver, err := NewLibvirtDriver(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	const jobID = "51111111-1111-4111-8111-111111111111"
	const orgID = "52222222-2222-4222-8222-222222222222"
	const projectID = "53333333-3333-4333-8333-333333333333"
	const resourceID = "54444444-4444-4444-8444-444444444444"
	job := contract.Job{
		ID: jobID, OrganizationID: orgID, ProjectID: projectID, ResourceID: resourceID,
		Operation: "provision", AttemptCount: 1, IdempotencyKey: jobID,
		Payload: contract.ResourcePayload{
			ResourceID: resourceID, OrganizationID: orgID, ProjectID: projectID,
			ResourceType: "compute.instance", ResourceKey: "compute.instances", Name: "libvirt-integration",
			Provider: "libvirt", Region: cfg.Region, Quantity: 1,
			Metadata: json.RawMessage(`{"compute":{"vcpus":1,"memory_mib":512,"disk_gib":2,"image":"` + image + `"}}`),
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	deleteJob := job
	deleteJob.ID = "61111111-1111-4111-8111-111111111111"
	deleteJob.IdempotencyKey = deleteJob.ID
	deleteJob.Operation = "delete"
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cleanupCancel()
		if err := driver.Delete(cleanupCtx, deleteJob); err != nil {
			t.Errorf("cleanup libvirt integration resource: %v", err)
		}
	}()
	result, err := driver.Provision(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	if result.ExternalResourceID == "" {
		t.Fatal("libvirt driver returned an empty external resource ID")
	}
	deleteJob.Payload.ExternalResourceID = result.ExternalResourceID
	if err := driver.Delete(ctx, deleteJob); err != nil {
		t.Fatal(err)
	}
}
