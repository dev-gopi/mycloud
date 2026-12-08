// Package inventory manages tenant-scoped resource records and lifecycle transitions.
package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
)

var (
	ErrInvalidInput        = errors.New("invalid resource input")
	ErrNotFound            = errors.New("resource not found")
	ErrConflict            = errors.New("resource lifecycle conflict")
	ErrForbidden           = errors.New("resource operation is not permitted")
	ErrNotConfigured       = errors.New("inventory repository is not configured")
	ErrIdempotencyConflict = errors.New("resource idempotency key was reused with a different request")
	ErrOutcomeUnknown      = errors.New("resource registration commit outcome is unknown")
)

const (
	StatusPending         = "pending"
	StatusProvisioning    = "provisioning"
	StatusActive          = "active"
	StatusUpdating        = "updating"
	StatusDeleting        = "deleting"
	StatusDeleted         = "deleted"
	StatusFailed          = "failed"
	DefaultReservationTTL = 15 * time.Minute
)

var resourceQuotaMapping = map[string]string{
	"compute.instance":  "compute.instances",
	"compute.vcpu":      "compute.vcpu",
	"compute.memory":    "compute.memory_mib",
	"storage.volume":    "storage.volume_gib",
	"network.public_ip": "network.public_ips",
}

var (
	uuidPattern        = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)
	keyPattern         = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	idempotencyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$`)
	namePattern        = regexp.MustCompile(`^[^\x00-\x1f\x7f]{1,128}$`)
	identifierPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,255}$`)
)

type CreateInput struct {
	ResourceType   string          `json:"resource_type"`
	ResourceKey    string          `json:"resource_key"`
	Name           string          `json:"name"`
	Provider       string          `json:"provider"`
	Region         string          `json:"region"`
	Quantity       int64           `json:"quantity"`
	IdempotencyKey string          `json:"idempotency_key"`
	Metadata       json.RawMessage `json:"metadata,omitempty"`
}

type TransitionInput struct {
	ToStatus           string `json:"to_status"`
	ExternalResourceID string `json:"external_resource_id,omitempty"`
	FailureReason      string `json:"failure_reason,omitempty"`
}

type Resource struct {
	ID                 string          `json:"id"`
	OrganizationID     string          `json:"organization_id"`
	ProjectID          string          `json:"project_id"`
	ResourceType       string          `json:"resource_type"`
	ResourceKey        string          `json:"resource_key"`
	Name               string          `json:"name"`
	Provider           string          `json:"provider"`
	Region             string          `json:"region"`
	Quantity           int64           `json:"quantity"`
	Status             string          `json:"status"`
	ExternalResourceID string          `json:"external_resource_id,omitempty"`
	ReservationID      string          `json:"reservation_id"`
	FailureReason      string          `json:"failure_reason,omitempty"`
	Metadata           json.RawMessage `json:"metadata,omitempty"`
	CreatedByUserID    string          `json:"created_by_user_id"`
	CreatedAt          time.Time       `json:"created_at"`
	UpdatedAt          time.Time       `json:"updated_at"`
	DeletedAt          *time.Time      `json:"deleted_at,omitempty"`
}

type LifecycleEvent struct {
	ID          string    `json:"id"`
	ResourceID  string    `json:"resource_id"`
	FromStatus  string    `json:"from_status,omitempty"`
	ToStatus    string    `json:"to_status"`
	ActorUserID string    `json:"actor_user_id"`
	Reason      string    `json:"reason,omitempty"`
	OccurredAt  time.Time `json:"occurred_at"`
}

// Operation describes a durable asynchronous operation associated with a resource.
type Operation struct {
	ID             string     `json:"id"`
	ResourceID     string     `json:"resource_id"`
	ResourceName   string     `json:"resource_name"`
	ResourceType   string     `json:"resource_type"`
	Operation      string     `json:"operation"`
	Status         string     `json:"status"`
	ResourceStatus string     `json:"resource_status"`
	AttemptCount   int        `json:"attempt_count"`
	MaxAttempts    int        `json:"max_attempts"`
	AvailableAt    time.Time  `json:"available_at"`
	LastError      string     `json:"last_error,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	CompletedAt    *time.Time `json:"completed_at,omitempty"`
	CanRetry       bool       `json:"can_retry"`
}

// OperationAttempt is an immutable record of an operation queue or worker event.
type OperationAttempt struct {
	ID           string    `json:"id"`
	OperationID  string    `json:"operation_id"`
	ResourceID   string    `json:"resource_id"`
	EventType    string    `json:"event_type"`
	Status       string    `json:"status"`
	AttemptCount int       `json:"attempt_count"`
	ErrorMessage string    `json:"error_message,omitempty"`
	AvailableAt  time.Time `json:"available_at"`
	OccurredAt   time.Time `json:"occurred_at"`
}

type OperationFilters struct {
	Status    string `json:"status,omitempty"`
	PageSize  int    `json:"page_size,omitempty"`
	PageToken string `json:"page_token,omitempty"`
}

type OperationPage struct {
	Items         []Operation `json:"items"`
	NextPageToken string      `json:"next_page_token,omitempty"`
}

type Repository interface {
	Create(context.Context, string, string, string, CreateInput, string) (Resource, error)
	Get(context.Context, string, string, string, string) (Resource, error)
	List(context.Context, string, string, string) ([]Resource, error)
	Transition(context.Context, string, string, string, string, TransitionInput) (Resource, error)
	ListEvents(context.Context, string, string, string, string) ([]LifecycleEvent, error)
}

type Application interface {
	Create(context.Context, string, string, string, CreateInput) (Resource, error)
	Get(context.Context, string, string, string, string) (Resource, error)
	List(context.Context, string, string, string) ([]Resource, error)
	Transition(context.Context, string, string, string, string, TransitionInput) (Resource, error)
	ListEvents(context.Context, string, string, string, string) ([]LifecycleEvent, error)
}

// OperationRepository is kept separate from the resource repository contract so
// implementations and tests can add operation history without changing callers
// that only manage inventory records.
type OperationRepository interface {
	ListOperations(context.Context, string, string, string, OperationFilters) (OperationPage, error)
	GetOperation(context.Context, string, string, string, string) (Operation, error)
	ListOperationAttempts(context.Context, string, string, string, string) ([]OperationAttempt, error)
}

// OperationApplication exposes customer-facing operation history and safe retry.
type OperationApplication interface {
	ListOperations(context.Context, string, string, string, OperationFilters) (OperationPage, error)
	GetOperation(context.Context, string, string, string, string) (Operation, error)
	ListOperationAttempts(context.Context, string, string, string, string) ([]OperationAttempt, error)
	RetryOperation(context.Context, string, string, string, string) (Operation, error)
}

func ValidateScope(userID, organizationID, projectID string) error {
	if !uuidPattern.MatchString(userID) || !uuidPattern.MatchString(organizationID) || !uuidPattern.MatchString(projectID) {
		return ErrInvalidInput
	}
	return nil
}
func ValidateCreate(input CreateInput) error {
	if input.ResourceType != strings.TrimSpace(input.ResourceType) || input.ResourceKey != strings.TrimSpace(input.ResourceKey) ||
		input.Name != strings.TrimSpace(input.Name) || input.Provider != strings.TrimSpace(input.Provider) || input.Region != strings.TrimSpace(input.Region) {
		return ErrInvalidInput
	}
	if !keyPattern.MatchString(input.ResourceType) || !keyPattern.MatchString(input.ResourceKey) || resourceQuotaMapping[input.ResourceType] != input.ResourceKey || !namePattern.MatchString(input.Name) ||
		!identifierPattern.MatchString(input.Provider) || !identifierPattern.MatchString(input.Region) || input.Quantity < 1 || input.Quantity > 1_000_000 ||
		!idempotencyPattern.MatchString(input.IdempotencyKey) || len(input.Metadata) > 16384 {
		return ErrInvalidInput
	}
	if len(input.Metadata) > 0 {
		var metadata map[string]json.RawMessage
		if json.Unmarshal(input.Metadata, &metadata) != nil || metadata == nil || len(metadata) > 64 {
			return ErrInvalidInput
		}
	}
	return nil
}
func ValidateTransitionInput(input TransitionInput) error {
	switch input.ToStatus {
	case StatusProvisioning, StatusActive, StatusUpdating, StatusDeleting, StatusFailed:
	default:
		return ErrInvalidInput
	}
	if len(input.FailureReason) > 512 || (input.FailureReason != "" && (input.FailureReason != strings.TrimSpace(input.FailureReason) || input.ToStatus != StatusFailed)) {
		return ErrInvalidInput
	}
	if input.ExternalResourceID != "" && (!identifierPattern.MatchString(input.ExternalResourceID) || input.ToStatus != StatusActive) {
		return ErrInvalidInput
	}
	return nil
}
func ValidateOperationFilters(filters OperationFilters) (OperationFilters, error) {
	if filters.PageSize == 0 {
		filters.PageSize = 50
	}
	if filters.PageSize < 1 || filters.PageSize > 100 {
		return OperationFilters{}, ErrInvalidInput
	}
	switch filters.Status {
	case "", "queued", "running", "retrying", "succeeded", "dead_letter":
	default:
		return OperationFilters{}, ErrInvalidInput
	}
	if filters.PageToken != "" && !uuidPattern.MatchString(filters.PageToken) {
		return OperationFilters{}, ErrInvalidInput
	}
	return filters, nil
}

func ValidateTransition(from, to string) error {
	allowed := map[string]map[string]bool{
		StatusPending:      {StatusProvisioning: true, StatusFailed: true, StatusDeleting: true},
		StatusProvisioning: {StatusActive: true, StatusFailed: true, StatusDeleting: true},
		StatusActive:       {StatusUpdating: true, StatusDeleting: true},
		StatusUpdating:     {StatusActive: true, StatusFailed: true, StatusDeleting: true},
		StatusFailed:       {StatusDeleting: true},
		StatusDeleting:     {StatusFailed: true}, StatusDeleted: {},
	}
	if from == to {
		return nil
	}
	if !allowed[from][to] {
		return ErrConflict
	}
	return nil
}
