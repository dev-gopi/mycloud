package iam

import (
	"context"
	"errors"
	"testing"
)

func TestAuthorizationRequestValidate(t *testing.T) {
	validUser := "f1a9c44a-bd09-4c31-b58d-809ac6c55c5b"
	validOrg := "292906f7-d3f4-4a29-88a2-702663486162"
	validProject := "a5306326-8ea0-4463-be50-df663301e025"

	tests := []struct {
		name string
		req  AuthorizationRequest
		want bool
	}{
		{"valid organization scope", AuthorizationRequest{SubjectUserID: validUser, Action: "organizations.members.read", Scope: Scope{Type: ScopeOrganization, OrganizationID: validOrg}}, true},
		{"valid project scope", AuthorizationRequest{SubjectUserID: validUser, Action: "compute.instances.create", Scope: Scope{Type: ScopeProject, ProjectID: validProject}}, true},
		{"project with organization", AuthorizationRequest{SubjectUserID: validUser, Action: "compute.instances.read", Scope: Scope{Type: ScopeProject, OrganizationID: validOrg, ProjectID: validProject}}, true},
		{"invalid subject", AuthorizationRequest{SubjectUserID: "not-uuid", Action: "organizations.read", Scope: Scope{Type: ScopeOrganization, OrganizationID: validOrg}}, false},
		{"invalid action", AuthorizationRequest{SubjectUserID: validUser, Action: "*", Scope: Scope{Type: ScopeOrganization, OrganizationID: validOrg}}, false},
		{"unknown scope", AuthorizationRequest{SubjectUserID: validUser, Action: "organizations.read", Scope: Scope{Type: "global", OrganizationID: validOrg}}, false},
		{"organization with project", AuthorizationRequest{SubjectUserID: validUser, Action: "organizations.read", Scope: Scope{Type: ScopeOrganization, OrganizationID: validOrg, ProjectID: validProject}}, false},
		{"project missing project ID", AuthorizationRequest{SubjectUserID: validUser, Action: "compute.instances.read", Scope: Scope{Type: ScopeProject}}, false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := test.req.Validate()
			if (err == nil) != test.want {
				t.Fatalf("Validate() error = %v, want success=%v", err, test.want)
			}
		})
	}
}

func TestRepositoryFailsClosedWhenNotConfigured(t *testing.T) {
	repository := NewRepository(nil)
	_, err := repository.Authorize(context.Background(), AuthorizationRequest{
		SubjectUserID: "f1a9c44a-bd09-4c31-b58d-809ac6c55c5b",
		Action:        "organizations.read",
		Scope:         Scope{Type: ScopeOrganization, OrganizationID: "292906f7-d3f4-4a29-88a2-702663486162"},
	})
	if !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("Authorize() error = %v, want ErrNotConfigured", err)
	}
}
