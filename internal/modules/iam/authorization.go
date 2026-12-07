package iam

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var (
	ErrInvalidRequest = errors.New("invalid authorization request")
	ErrNotConfigured  = errors.New("IAM authorizer is not configured")
)

const (
	ScopeOrganization = "organization"
	ScopeProject      = "project"
)

var (
	uuidPattern               = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	permissionPattern         = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*){1,5}$`)
	projectResourceARNPattern = regexp.MustCompile(`^mycloud:organization:[0-9a-fA-F-]{36}:project:[0-9a-fA-F-]{36}(:resource:[0-9a-fA-F-]{36})?$`)
)

type Scope struct {
	Type           string
	OrganizationID string
	ProjectID      string
	ResourceARN    string
}

type AuthorizationRequest struct {
	SubjectUserID string
	Action        string
	Scope         Scope
}

type Decision struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
}

// Authorizer is the policy decision point used by API middleware and future
// service-level authorization checks. Implementations must fail closed.
type Authorizer interface {
	Authorize(context.Context, AuthorizationRequest) (Decision, error)
}

func (r AuthorizationRequest) Validate() error {
	if !isUUID(r.SubjectUserID) {
		return fmt.Errorf("subject user ID: %w", ErrInvalidRequest)
	}
	action := strings.TrimSpace(r.Action)
	if action == "" || action != r.Action || len(action) > 128 || !permissionPattern.MatchString(action) {
		return fmt.Errorf("action: %w", ErrInvalidRequest)
	}
	switch r.Scope.Type {
	case ScopeOrganization:
		if !isUUID(r.Scope.OrganizationID) || r.Scope.ProjectID != "" {
			return fmt.Errorf("organization scope: %w", ErrInvalidRequest)
		}
		if r.Scope.ResourceARN != "" && strings.ToLower(r.Scope.ResourceARN) != CanonicalResourceARN(Scope{Type: ScopeOrganization, OrganizationID: r.Scope.OrganizationID}) {
			return fmt.Errorf("organization resource ARN: %w", ErrInvalidRequest)
		}
	case ScopeProject:
		if !isUUID(r.Scope.ProjectID) {
			return fmt.Errorf("project scope: %w", ErrInvalidRequest)
		}
		if r.Scope.OrganizationID != "" && !isUUID(r.Scope.OrganizationID) {
			return fmt.Errorf("project organization ID: %w", ErrInvalidRequest)
		}
		if r.Scope.ResourceARN != "" {
			base := CanonicalResourceARN(Scope{Type: ScopeProject, OrganizationID: r.Scope.OrganizationID, ProjectID: r.Scope.ProjectID})
			resourceARN := strings.ToLower(r.Scope.ResourceARN)
			if r.Scope.OrganizationID == "" || !projectResourceARNPattern.MatchString(resourceARN) || (resourceARN != base && !strings.HasPrefix(resourceARN, base+":resource:")) {
				return fmt.Errorf("project resource ARN: %w", ErrInvalidRequest)
			}
		}
	default:
		return fmt.Errorf("scope type: %w", ErrInvalidRequest)
	}
	return nil
}

func isUUID(value string) bool { return uuidPattern.MatchString(value) }
