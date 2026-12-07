package hostagent

import "testing"

func TestLibvirtNetworkIsActive(t *testing.T) {
	tests := []struct {
		name     string
		output   string
		expected bool
	}{
		{
			name:     "aligned active output",
			output:   "Name: default\nActive:           yes\nPersistent: yes\n",
			expected: true,
		},
		{
			name:     "tab separated active output",
			output:   "Active:\tYES\n",
			expected: true,
		},
		{
			name:     "inactive network",
			output:   "Active:           no\n",
			expected: false,
		},
		{
			name:     "missing active field",
			output:   "Name: default\nPersistent: yes\n",
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := libvirtNetworkIsActive([]byte(tt.output))
			if got != tt.expected {
				t.Fatalf("expected %v, got %v", tt.expected, got)
			}
		})
	}
}
