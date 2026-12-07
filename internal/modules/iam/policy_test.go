package iam

import (
	"errors"
	"testing"
)

const (
	policyTestOrgID      = "292906f7-d3f4-4a29-88a2-702663486162"
	policyTestProjectID  = "392906f7-d3f4-4a29-88a2-702663486163"
	policyTestResourceID = "492906f7-d3f4-4a29-88a2-702663486164"
)

func validTestPolicy(scopeType, projectID, resource string) PolicyDocument {
	return PolicyDocument{
		Version: PolicyDocumentVersion,
		Statements: []PolicyStatement{{
			SID: "ReadResources", Effect: "Allow",
			Actions:   []string{"inventory.resources.read"},
			Resources: []string{resource},
		}},
	}
}

func TestValidatePolicyDocumentAcceptsOrganizationAndProjectResources(t *testing.T) {
	orgResource := "mycloud:organization:" + policyTestOrgID + ":project:*"
	if err := ValidatePolicyDocument(policyTestOrgID, "", ScopeOrganization, validTestPolicy(ScopeOrganization, "", orgResource)); err != nil {
		t.Fatalf("organization policy rejected: %v", err)
	}
	projectResource := "mycloud:organization:" + policyTestOrgID + ":project:" + policyTestProjectID + ":resource:*"
	if err := ValidatePolicyDocument(policyTestOrgID, policyTestProjectID, ScopeProject, validTestPolicy(ScopeProject, policyTestProjectID, projectResource)); err != nil {
		t.Fatalf("project policy rejected: %v", err)
	}
}

func TestValidatePolicyDocumentRejectsCrossTenantAndCrossProjectResources(t *testing.T) {
	otherOrg := "592906f7-d3f4-4a29-88a2-702663486165"
	resource := "mycloud:organization:" + otherOrg + ":project:*"
	if err := ValidatePolicyDocument(policyTestOrgID, "", ScopeOrganization, validTestPolicy(ScopeOrganization, "", resource)); !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("cross-tenant resource error = %v, want ErrInvalidPolicy", err)
	}
	otherProject := "692906f7-d3f4-4a29-88a2-702663486166"
	resource = "mycloud:organization:" + policyTestOrgID + ":project:" + otherProject
	if err := ValidatePolicyDocument(policyTestOrgID, policyTestProjectID, ScopeProject, validTestPolicy(ScopeProject, policyTestProjectID, resource)); !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("cross-project resource error = %v, want ErrInvalidPolicy", err)
	}
}

func TestValidatePolicyDocumentRejectsReservedIAMActions(t *testing.T) {
	for _, action := range []string{"iam.policies.manage", "iam.policies.read", "iam.role_bindings.manage", "organizations.members.manage", "organizations.delete"} {
		document := PolicyDocument{Version: PolicyDocumentVersion, Statements: []PolicyStatement{{
			Effect: "Allow", Actions: []string{action}, Resources: []string{"mycloud:organization:" + policyTestOrgID},
		}}}
		if err := ValidatePolicyDocument(policyTestOrgID, "", ScopeOrganization, document); !errors.Is(err, ErrInvalidPolicy) {
			t.Errorf("reserved action %q error = %v, want ErrInvalidPolicy", action, err)
		}
	}
}

func TestValidatePolicyDocumentRejectsWildcardActionsAndBadEffects(t *testing.T) {
	cases := []PolicyDocument{
		{Version: PolicyDocumentVersion, Statements: []PolicyStatement{{Effect: "Allow", Actions: []string{"*"}, Resources: []string{"mycloud:organization:" + policyTestOrgID}}}},
		{Version: PolicyDocumentVersion, Statements: []PolicyStatement{{Effect: "Block", Actions: []string{"inventory.resources.read"}, Resources: []string{"mycloud:organization:" + policyTestOrgID}}}},
	}
	for _, document := range cases {
		if err := ValidatePolicyDocument(policyTestOrgID, "", ScopeOrganization, document); !errors.Is(err, ErrInvalidPolicy) {
			t.Errorf("invalid policy error = %v, want ErrInvalidPolicy", err)
		}
	}
}

func TestValidatePolicyDocumentRejectsDuplicateStatementIDs(t *testing.T) {
	resource := "mycloud:organization:" + policyTestOrgID
	document := PolicyDocument{Version: PolicyDocumentVersion, Statements: []PolicyStatement{
		{SID: "Duplicate", Effect: "Allow", Actions: []string{"organizations.read"}, Resources: []string{resource}},
		{SID: "Duplicate", Effect: "Deny", Actions: []string{"organizations.update"}, Resources: []string{resource}},
	}}
	if err := ValidatePolicyDocument(policyTestOrgID, "", ScopeOrganization, document); !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("duplicate SID error = %v, want ErrInvalidPolicy", err)
	}
}

func TestCanonicalResourceARN(t *testing.T) {
	got := CanonicalResourceARN(Scope{Type: ScopeProject, OrganizationID: policyTestOrgID, ProjectID: policyTestProjectID, ResourceARN: "mycloud:organization:" + policyTestOrgID + ":project:" + policyTestProjectID + ":resource:" + policyTestResourceID})
	want := "mycloud:organization:" + policyTestOrgID + ":project:" + policyTestProjectID + ":resource:" + policyTestResourceID
	if got != want {
		t.Fatalf("CanonicalResourceARN() = %q, want %q", got, want)
	}
}

func TestCanonicalResourceARNNormalizesUUIDCase(t *testing.T) {
	got := CanonicalResourceARN(Scope{
		Type:           ScopeProject,
		OrganizationID: "292906F7-D3F4-4A29-88A2-702663486162",
		ProjectID:      "392906F7-D3F4-4A29-88A2-702663486163",
	})
	want := "mycloud:organization:292906f7-d3f4-4a29-88a2-702663486162:project:392906f7-d3f4-4a29-88a2-702663486163"
	if got != want {
		t.Fatalf("CanonicalResourceARN() = %q, want %q", got, want)
	}
}
