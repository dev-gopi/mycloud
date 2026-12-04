package inventory

import "testing"

func TestValidateCreate(t *testing.T) {
	good := CreateInput{ResourceType: "compute.instance", ResourceKey: "compute.instances", Name: "api-node-01", Provider: "libvirt", Region: "ap-south-1", Quantity: 1, IdempotencyKey: "resource-create-0001"}
	if err := ValidateCreate(good); err != nil {
		t.Fatalf("valid input rejected: %v", err)
	}
	wrongMapping := good
	wrongMapping.ResourceKey = "storage.volume_gib"
	if err := ValidateCreate(wrongMapping); err == nil {
		t.Fatal("resource type / quota key mismatch should be rejected")
	}
	cases := []CreateInput{good, good, good, good, good}
	cases[0].ResourceType = "Compute.Instance"
	cases[1].Quantity = 0
	cases[2].IdempotencyKey = "short"
	cases[3].Name = ""
	cases[4].ResourceKey = "compute.instances; DROP TABLE quotas.usage"
	for i, input := range cases {
		if ValidateCreate(input) == nil {
			t.Errorf("case %d should be invalid", i)
		}
	}
}
func TestLifecycleTransitionGraph(t *testing.T) {
	allowed := [][2]string{{StatusPending, StatusProvisioning}, {StatusProvisioning, StatusActive}, {StatusActive, StatusUpdating}, {StatusUpdating, StatusActive}, {StatusActive, StatusDeleting}, {StatusDeleting, StatusDeleted}}
	for _, pair := range allowed {
		if err := ValidateTransition(pair[0], pair[1]); err != nil {
			t.Errorf("%s -> %s rejected: %v", pair[0], pair[1], err)
		}
	}
	denied := [][2]string{{StatusPending, StatusActive}, {StatusDeleted, StatusActive}, {StatusActive, StatusProvisioning}, {StatusDeleted, StatusDeleting}, {StatusFailed, StatusActive}, {StatusFailed, StatusProvisioning}}
	for _, pair := range denied {
		if err := ValidateTransition(pair[0], pair[1]); err == nil {
			t.Errorf("%s -> %s unexpectedly allowed", pair[0], pair[1])
		}
	}
	if err := ValidateTransition(StatusActive, StatusActive); err != nil {
		t.Fatalf("same-state retry should be idempotent: %v", err)
	}
}

func TestValidateMetadataAndTransitionInput(t *testing.T) {
	input := CreateInput{ResourceType: "compute.instance", ResourceKey: "compute.instances", Name: "vm", Provider: "libvirt", Region: "local-1", Quantity: 1, IdempotencyKey: "inventory-create-0001", Metadata: []byte(`["not","an","object"]`)}
	if err := ValidateCreate(input); err == nil {
		t.Fatal("array metadata should be rejected")
	}
	input.Metadata = []byte(`{"owner":"platform"}`)
	if err := ValidateCreate(input); err != nil {
		t.Fatalf("valid metadata rejected: %v", err)
	}
	if err := ValidateTransitionInput(TransitionInput{ToStatus: StatusActive, ExternalResourceID: "provider-vm-001"}); err != nil {
		t.Fatalf("valid active transition rejected: %v", err)
	}
	if err := ValidateTransitionInput(TransitionInput{ToStatus: StatusActive, FailureReason: "not a failure"}); err == nil {
		t.Fatal("failure reason on active transition should be rejected")
	}
	if err := ValidateTransitionInput(TransitionInput{ToStatus: StatusDeleted, ExternalResourceID: "provider-vm-001"}); err == nil {
		t.Fatal("external ID on non-active transition should be rejected")
	}
}
