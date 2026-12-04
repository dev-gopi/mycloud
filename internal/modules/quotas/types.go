// Package quotas provides tenant-scoped resource limits, usage accounting and
// atomic, idempotent resource reservations for future provisioning services.
package quotas

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	ErrInvalidInput         = errors.New("invalid quota request")
	ErrNotFound             = errors.New("quota resource or reservation not found")
	ErrForbidden            = errors.New("quota operation is not permitted")
	ErrQuotaNotConfigured   = errors.New("resource quota is not configured")
	ErrQuotaExceeded        = errors.New("resource quota exceeded")
	ErrLimitBelowUsage      = errors.New("quota limit is below current usage")
	ErrIdempotencyConflict  = errors.New("idempotency key was used for a different request")
	ErrReservationNotActive = errors.New("reservation is no longer active")
	ErrReservationExpired   = errors.New("reservation expired before commit")
	ErrNotConfigured        = errors.New("quota repository is not configured")
)

const (
	DefaultReservationTTL = 5 * time.Minute
	MinReservationTTL     = 1 * time.Second
	MaxReservationTTL     = 24 * time.Hour
	MaxReservationItems   = 20
)

var (
	resourceKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	idempotencyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$`)
	uuidPattern        = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89aAbB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)
)

type QuotaView struct {
	ResourceKey           string `json:"resource_key"`
	Unit                  string `json:"unit"`
	Description           string `json:"description"`
	OrganizationLimit     *int64 `json:"organization_limit,omitempty"`
	ProjectLimit          *int64 `json:"project_limit,omitempty"`
	EffectiveLimit        *int64 `json:"effective_limit,omitempty"`
	Allocated             *int64 `json:"allocated,omitempty"`
	Reserved              *int64 `json:"reserved,omitempty"`
	Available             *int64 `json:"available,omitempty"`
	OrganizationAllocated *int64 `json:"organization_allocated,omitempty"`
	OrganizationReserved  *int64 `json:"organization_reserved,omitempty"`
}

type ResourceRequest struct {
	ResourceKey string `json:"resource_key"`
	Quantity    int64  `json:"quantity"`
}

type Reservation struct {
	ID                 string            `json:"id"`
	OrganizationID     string            `json:"organization_id"`
	ProjectID          string            `json:"project_id"`
	CreatedByUserID    string            `json:"created_by_user_id"`
	IdempotencyKey     string            `json:"idempotency_key"`
	Status             string            `json:"status"`
	ExpiresAt          time.Time         `json:"expires_at"`
	ExternalResourceID string            `json:"external_resource_id,omitempty"`
	Items              []ResourceRequest `json:"items"`
}

type Application interface {
	List(context.Context, string, string, string) ([]QuotaView, error)
	SetLimit(context.Context, string, string, string, string, int64) (QuotaView, error)
}

type ReservationManager interface {
	ReserveResources(context.Context, string, string, string, string, []ResourceRequest, time.Duration) (Reservation, error)
	CommitReservation(context.Context, string, string, string, string) (Reservation, error)
	ReleaseReservation(context.Context, string, string, string) (Reservation, error)
	ExpireReservations(context.Context, string, string, int) (int, error)
}

func ValidateScope(userID, organizationID, projectID string) error {
	if !uuidPattern.MatchString(userID) || !uuidPattern.MatchString(organizationID) {
		return ErrInvalidInput
	}
	if projectID != "" && !uuidPattern.MatchString(projectID) {
		return ErrInvalidInput
	}
	return nil
}

func ValidateResourceKey(value string) error {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 96 || value != strings.TrimSpace(value) || !resourceKeyPattern.MatchString(value) {
		return ErrInvalidInput
	}
	return nil
}

func ValidateIdempotencyKey(value string) error {
	if !idempotencyPattern.MatchString(value) {
		return ErrInvalidInput
	}
	return nil
}

func NormalizeResourceRequests(items []ResourceRequest) ([]ResourceRequest, error) {
	if len(items) < 1 || len(items) > MaxReservationItems {
		return nil, ErrInvalidInput
	}
	normalized := append([]ResourceRequest(nil), items...)
	seen := make(map[string]struct{}, len(normalized))
	for i := range normalized {
		normalized[i].ResourceKey = strings.TrimSpace(normalized[i].ResourceKey)
		if err := ValidateResourceKey(normalized[i].ResourceKey); err != nil || normalized[i].Quantity <= 0 {
			return nil, ErrInvalidInput
		}
		if _, exists := seen[normalized[i].ResourceKey]; exists {
			return nil, ErrInvalidInput
		}
		seen[normalized[i].ResourceKey] = struct{}{}
	}
	sort.Slice(normalized, func(i, j int) bool {
		return normalized[i].ResourceKey < normalized[j].ResourceKey
	})
	return normalized, nil
}

func ValidateReservationTTL(ttl time.Duration) error {
	if ttl < MinReservationTTL || ttl > MaxReservationTTL {
		return ErrInvalidInput
	}
	return nil
}
