package compute

import "testing"

func TestValidateRegisterHostInput(t *testing.T) {
	valid := RegisterHostInput{Name: "compute-01", Region: "local-1", AgentURL: "https://compute-01.internal:9443", ServerName: "compute-01.internal"}
	if err := ValidateRegisterHostInput(valid); err != nil {
		t.Fatalf("valid host rejected: %v", err)
	}
	cases := []RegisterHostInput{
		{Name: "../escape", Region: "local-1", AgentURL: valid.AgentURL, ServerName: valid.ServerName},
		{Name: "compute-01", Region: "local 1", AgentURL: valid.AgentURL, ServerName: valid.ServerName},
		{Name: "compute-01", Region: "local-1", AgentURL: "http://compute-01.internal:9443", ServerName: valid.ServerName},
		{Name: "compute-01", Region: "local-1", AgentURL: "https://user:pass@compute-01.internal", ServerName: valid.ServerName},
		{Name: "compute-01", Region: "local-1", AgentURL: valid.AgentURL, ServerName: "bad name"},
	}
	for i, input := range cases {
		if err := ValidateRegisterHostInput(input); err == nil {
			t.Errorf("case %d: invalid host input accepted", i)
		}
	}
}

func TestValidateCapacity(t *testing.T) {
	valid := Capacity{TotalVCPUs: 16, AvailableVCPUs: 12, TotalMemoryMiB: 32768, AvailableMemoryMiB: 16384, TotalDiskGiB: 500, AvailableDiskGiB: 420}
	if err := ValidateCapacity(valid); err != nil {
		t.Fatalf("valid capacity rejected: %v", err)
	}
	invalid := valid
	invalid.AvailableVCPUs = 17
	if err := ValidateCapacity(invalid); err == nil {
		t.Fatal("available vCPU count above total must be rejected")
	}
	invalid = valid
	invalid.AvailableMemoryMiB = 32769
	if err := ValidateCapacity(invalid); err == nil {
		t.Fatal("available memory above total must be rejected")
	}
	invalid = valid
	invalid.AvailableDiskGiB = -1
	if err := ValidateCapacity(invalid); err == nil {
		t.Fatal("negative free disk must be rejected")
	}
}
