// Package contract contains the versioned-by-JSON data contract shared by the
// control-plane provisioning worker and the isolated compute host agent. It
// intentionally has no database or infrastructure dependencies.
package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

var ErrInvalidInput = errors.New("invalid provisioning input")

type Job struct {
	ID             string          `json:"id"`
	OrganizationID string          `json:"organization_id"`
	ProjectID      string          `json:"project_id"`
	ResourceID     string          `json:"resource_id"`
	Operation      string          `json:"operation"`
	AttemptCount   int             `json:"attempt_count"`
	IdempotencyKey string          `json:"idempotency_key"`
	Payload        ResourcePayload `json:"payload"`
	Placement      *Placement      `json:"placement,omitempty"`
}

type Placement struct {
	HostID     string `json:"host_id"`
	Region     string `json:"region"`
	AgentURL   string `json:"agent_url"`
	ServerName string `json:"server_name"`
}

type ResourcePayload struct {
	ResourceID         string          `json:"resource_id"`
	ExternalResourceID string          `json:"external_resource_id"`
	ReservationID      string          `json:"reservation_id"`
	ResourceType       string          `json:"resource_type"`
	ResourceKey        string          `json:"resource_key"`
	Name               string          `json:"name"`
	Provider           string          `json:"provider"`
	Region             string          `json:"region"`
	Quantity           int64           `json:"quantity"`
	Metadata           json.RawMessage `json:"metadata"`
	OrganizationID     string          `json:"organization_id"`
	ProjectID          string          `json:"project_id"`
}

type Result struct {
	ExternalResourceID string `json:"external_resource_id,omitempty"`
}

type PermanentError struct{ Err error }

func (e PermanentError) Error() string {
	if e.Err == nil {
		return "permanent provider error"
	}
	return e.Err.Error()
}

func (e PermanentError) Unwrap() error { return e.Err }

func IsPermanent(err error) bool {
	var target PermanentError
	return errors.As(err, &target)
}

func ValidateJob(j Job) error {
	if j.ID == "" || j.OrganizationID == "" || j.ProjectID == "" || j.ResourceID == "" ||
		(j.Operation != "provision" && j.Operation != "delete") || j.AttemptCount < 1 || j.IdempotencyKey != j.ID ||
		j.Payload.ResourceID != j.ResourceID || j.Payload.OrganizationID != j.OrganizationID ||
		j.Payload.ProjectID != j.ProjectID || strings.TrimSpace(j.Payload.Provider) == "" ||
		strings.TrimSpace(j.Payload.Name) == "" || j.Payload.Quantity < 1 {
		return fmt.Errorf("%w: job identity or payload is inconsistent", ErrInvalidInput)
	}
	if len(j.Payload.Metadata) > 0 && !json.Valid(j.Payload.Metadata) {
		return ErrInvalidInput
	}
	return nil
}
