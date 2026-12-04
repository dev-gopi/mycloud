// Package metering records immutable, tenant-scoped measurements and exposes
// read-only hourly/current projections for reporting and quota reconciliation.
package metering

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"regexp"
	"strings"
	"time"
)

var (
	ErrInvalidInput        = errors.New("invalid metering input")
	ErrNotFound            = errors.New("metering metric or scope not found")
	ErrForbidden           = errors.New("metering operation is not permitted")
	ErrIdempotencyConflict = errors.New("source event id was already used for a different event")
	ErrNotConfigured       = errors.New("metering repository is not configured")
)

const (
	MeasurementGauge      = "gauge"
	MeasurementCounter    = "counter"
	MaxMetadataBytes      = 8 * 1024
	MaxMetadataProperties = 64
	MaxCounterWindow      = 24 * time.Hour
	MaxHourlyRange        = 31 * 24 * time.Hour
)

var (
	metricKeyPattern  = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)
	sourceIDPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{7,127}$`)
	quantityPattern   = regexp.MustCompile(`^(0|[1-9][0-9]{0,17})(\.[0-9]{1,6})?$`)
	identifierPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89aAbB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)
)

// EventInput.Quantity is a decimal string, not float64, so metering values
// retain their exact decimal representation across JSON and PostgreSQL NUMERIC.
// Gauge events are point-in-time observations (period_start == period_end).
// Counter events are additive usage over [period_start, period_end).
type EventInput struct {
	MetricKey     string          `json:"metric_key"`
	SourceID      string          `json:"source_id"`
	SourceEventID string          `json:"source_event_id"`
	Quantity      string          `json:"quantity"`
	PeriodStart   time.Time       `json:"period_start"`
	PeriodEnd     time.Time       `json:"period_end"`
	Metadata      json.RawMessage `json:"metadata,omitempty"`
}

type UsageEvent struct {
	ID              string    `json:"id"`
	OrganizationID  string    `json:"organization_id"`
	ProjectID       string    `json:"project_id"`
	MetricKey       string    `json:"metric_key"`
	Unit            string    `json:"unit"`
	MeasurementType string    `json:"measurement_type"`
	SourceID        string    `json:"source_id"`
	SourceEventID   string    `json:"source_event_id"`
	Quantity        string    `json:"quantity"`
	PeriodStart     time.Time `json:"period_start"`
	PeriodEnd       time.Time `json:"period_end"`
	ReceivedAt      time.Time `json:"received_at"`
	Duplicate       bool      `json:"duplicate,omitempty"`
}

type HourlyBucket struct {
	BucketStart   time.Time `json:"bucket_start"`
	EventCount    int64     `json:"event_count"`
	QuantityTotal string    `json:"quantity_total"`
	MinQuantity   string    `json:"min_quantity"`
	MaxQuantity   string    `json:"max_quantity"`
	FirstEventAt  time.Time `json:"first_event_at"`
	LastEventAt   time.Time `json:"last_event_at"`
}

type HourlyUsage struct {
	MetricKey string         `json:"metric_key"`
	Unit      string         `json:"unit"`
	From      time.Time      `json:"from"`
	To        time.Time      `json:"to"`
	Buckets   []HourlyBucket `json:"buckets"`
}

type ReconciliationItem struct {
	ResourceKey         string     `json:"resource_key"`
	Unit                string     `json:"unit"`
	Allocated           int64      `json:"allocated"`
	ObservedQuantity    *string    `json:"observed_quantity,omitempty"`
	Difference          *string    `json:"difference,omitempty"`
	ObservedSourceCount int64      `json:"observed_source_count"`
	LatestObservedAt    *time.Time `json:"latest_observed_at,omitempty"`
	Status              string     `json:"status"`
}

type Application interface {
	Ingest(context.Context, string, string, string, EventInput) (UsageEvent, error)
	Hourly(context.Context, string, string, string, string, time.Time, time.Time) (HourlyUsage, error)
	ReconcileProject(context.Context, string, string, string) ([]ReconciliationItem, error)
}

func ValidateScope(userID, organizationID, projectID string) error {
	if !identifierPattern.MatchString(userID) || !identifierPattern.MatchString(organizationID) ||
		!identifierPattern.MatchString(projectID) {
		return ErrInvalidInput
	}
	return nil
}

func ValidateMetricKey(value string) error {
	if value != strings.TrimSpace(value) || len(value) == 0 || len(value) > 96 || !metricKeyPattern.MatchString(value) {
		return ErrInvalidInput
	}
	return nil
}

func ValidateSourceIdentifier(value string) error {
	if !sourceIDPattern.MatchString(value) {
		return ErrInvalidInput
	}
	return nil
}

func ValidateQuantity(value string, allowZero bool) error {
	if !quantityPattern.MatchString(value) {
		return ErrInvalidInput
	}
	rational, ok := new(big.Rat).SetString(value)
	if !ok {
		return ErrInvalidInput
	}
	if rational.Sign() < 0 || (!allowZero && rational.Sign() == 0) {
		return ErrInvalidInput
	}
	return nil
}

func ValidateEventPeriod(measurementType string, start, end, now time.Time) error {
	if start.IsZero() || end.IsZero() {
		return ErrInvalidInput
	}
	start = start.UTC().Truncate(time.Microsecond)
	end = end.UTC().Truncate(time.Microsecond)
	if end.After(now.UTC().Add(5 * time.Minute)) {
		return ErrInvalidInput
	}
	switch measurementType {
	case MeasurementGauge:
		if !start.Equal(end) {
			return ErrInvalidInput
		}
	case MeasurementCounter:
		if !end.After(start) || end.Sub(start) > MaxCounterWindow {
			return ErrInvalidInput
		}
	default:
		return ErrInvalidInput
	}
	return nil
}

func NormalizeMetadata(value []byte) ([]byte, error) {
	if len(value) == 0 {
		return []byte(`{}`), nil
	}
	if len(value) > MaxMetadataBytes {
		return nil, ErrInvalidInput
	}
	trimmed := strings.TrimSpace(string(value))
	if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return nil, ErrInvalidInput
	}
	// Decode into an object (rather than any) so JSON null, arrays and scalars
	// are rejected, and keep the API/OpenAPI/DB property cap in sync.
	var object map[string]json.RawMessage
	if err := json.Unmarshal(value, &object); err != nil || object == nil || len(object) > MaxMetadataProperties {
		return nil, ErrInvalidInput
	}
	return []byte(trimmed), nil
}

func ValidateHourlyRange(from, to time.Time) error {
	if from.IsZero() || to.IsZero() || !to.After(from) {
		return ErrInvalidInput
	}
	from = from.UTC()
	to = to.UTC()
	if from.Minute() != 0 || from.Second() != 0 || from.Nanosecond() != 0 ||
		to.Minute() != 0 || to.Second() != 0 || to.Nanosecond() != 0 ||
		to.Sub(from) > MaxHourlyRange {
		return ErrInvalidInput
	}
	return nil
}
