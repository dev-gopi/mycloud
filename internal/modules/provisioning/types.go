// Package provisioning provides durable asynchronous resource provisioning.
package provisioning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var (
	ErrNotConfigured = errors.New("provisioning component is not configured")
	ErrInvalidInput  = errors.New("invalid provisioning input")
	workerIDPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
)

type Job struct {
	ID             string          `json:"id"`
	OrganizationID string          `json:"organization_id"`
	ProjectID      string          `json:"project_id"`
	ResourceID     string          `json:"resource_id"`
	Operation      string          `json:"operation"`
	AttemptCount   int             `json:"attempt_count"`
	IdempotencyKey string          `json:"idempotency_key"`
	Payload        ResourcePayload `json:"payload"`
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

type Result struct{ ExternalResourceID string }

type Provider interface {
	Provision(context.Context, Job) (Result, error)
	Delete(context.Context, Job) error
}

type PermanentError struct{ Err error }

func (e PermanentError) Error() string {
	if e.Err == nil {
		return "permanent provider error"
	}
	return e.Err.Error()
}
func (e PermanentError) Unwrap() error { return e.Err }

func IsPermanent(err error) bool { var target PermanentError; return errors.As(err, &target) }

type Store interface {
	Claim(context.Context, string, int, time.Duration) ([]Job, error)
	Finish(context.Context, string, string, Result, error, bool, time.Duration) (string, error)
}

type Config struct {
	WorkerID      string
	PollInterval  time.Duration
	LeaseDuration time.Duration
	RetryBase     time.Duration
	RetryMaximum  time.Duration
	BatchSize     int
}

func (c Config) Validate() error {
	if !workerIDPattern.MatchString(c.WorkerID) || c.PollInterval < time.Second || c.PollInterval > time.Hour ||
		c.LeaseDuration < 10*time.Second || c.LeaseDuration > time.Hour || c.RetryBase < time.Second ||
		c.RetryMaximum < c.RetryBase || c.RetryMaximum > time.Hour || c.BatchSize < 1 || c.BatchSize > 100 {
		return ErrInvalidInput
	}
	return nil
}

func RetryDelay(base, maximum time.Duration, attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := base
	for i := 1; i < attempt && delay < maximum; i++ {
		if delay > maximum/2 {
			return maximum
		}
		delay *= 2
	}
	if delay > maximum {
		return maximum
	}
	return delay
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
