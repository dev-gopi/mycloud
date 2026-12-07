// Package compute manages tenant-owned compute hosts, capacity telemetry and
// scheduler placement for resources provisioned through the libvirt provider.
package compute

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	ErrInvalidInput  = errors.New("invalid compute host request")
	ErrNotFound      = errors.New("compute host not found")
	ErrForbidden     = errors.New("compute host operation is not permitted")
	ErrConflict      = errors.New("compute host already exists or state transition is invalid")
	ErrUnauthorized  = errors.New("compute host credential is invalid")
	ErrNotConfigured = errors.New("compute host service is not configured")
)

var (
	uuidPattern   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89aAbB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)
	namePattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	regionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	dnsPattern    = regexp.MustCompile(`^(?i:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)(?:\.(?i:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?))*$`)
)

const (
	HostPending  = "pending"
	HostOnline   = "online"
	HostOffline  = "offline"
	HostDraining = "draining"
	HostDisabled = "disabled"
)

type RegisterHostInput struct {
	Name       string `json:"name"`
	Region     string `json:"region"`
	AgentURL   string `json:"agent_url"`
	ServerName string `json:"server_name"`
}

type SetHostStatusInput struct {
	Status string `json:"status"`
}

type Capacity struct {
	TotalVCPUs         int       `json:"total_vcpus"`
	AvailableVCPUs     int       `json:"available_vcpus"`
	TotalMemoryMiB     int64     `json:"total_memory_mib"`
	AvailableMemoryMiB int64     `json:"available_memory_mib"`
	TotalDiskGiB       int64     `json:"total_disk_gib"`
	AvailableDiskGiB   int64     `json:"available_disk_gib"`
	ReportedAt         time.Time `json:"reported_at,omitempty"`
}

type Host struct {
	ID              string     `json:"id"`
	OrganizationID  string     `json:"organization_id"`
	Name            string     `json:"name"`
	Region          string     `json:"region"`
	AgentURL        string     `json:"agent_url"`
	ServerName      string     `json:"server_name"`
	Status          string     `json:"status"`
	LastHeartbeatAt *time.Time `json:"last_heartbeat_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	Capacity        *Capacity  `json:"capacity,omitempty"`
}

type Registration struct {
	Host            Host   `json:"host"`
	EnrollmentToken string `json:"enrollment_token"`
}

type Repository interface {
	Register(ctx context.Context, userID, organizationID string, input RegisterHostInput, tokenHash []byte) (Host, error)
	List(ctx context.Context, userID, organizationID string) ([]Host, error)
	Get(ctx context.Context, userID, organizationID, hostID string) (Host, error)
	SetStatus(ctx context.Context, userID, organizationID, hostID, status string) (Host, error)
	Heartbeat(ctx context.Context, hostID string, tokenHash []byte, capacity Capacity) error
}

type Application interface {
	Register(ctx context.Context, userID, organizationID string, input RegisterHostInput) (Registration, error)
	List(ctx context.Context, userID, organizationID string) ([]Host, error)
	Get(ctx context.Context, userID, organizationID, hostID string) (Host, error)
	SetStatus(ctx context.Context, userID, organizationID, hostID string, input SetHostStatusInput) (Host, error)
	Heartbeat(ctx context.Context, hostID, token string, capacity Capacity) error
}

func ValidateScope(userID, organizationID string) error {
	if !uuidPattern.MatchString(userID) || !uuidPattern.MatchString(organizationID) {
		return ErrInvalidInput
	}
	return nil
}

func ValidateRegisterHostInput(input RegisterHostInput) error {
	if input.Name != strings.TrimSpace(input.Name) || input.Region != strings.TrimSpace(input.Region) ||
		input.AgentURL != strings.TrimSpace(input.AgentURL) || input.ServerName != strings.TrimSpace(input.ServerName) ||
		!namePattern.MatchString(input.Name) || !regionPattern.MatchString(input.Region) ||
		!dnsPattern.MatchString(input.ServerName) || len(input.ServerName) > 253 {
		return ErrInvalidInput
	}
	u, err := url.Parse(input.AgentURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return ErrInvalidInput
	}
	return nil
}

func ValidateSetHostStatus(input SetHostStatusInput) error {
	switch input.Status {
	case HostDraining, HostDisabled, HostOnline:
		return nil
	default:
		return ErrInvalidInput
	}
}

func ValidateCapacity(c Capacity) error {
	if c.TotalVCPUs < 1 || c.TotalVCPUs > 4096 || c.AvailableVCPUs < 0 || c.AvailableVCPUs > c.TotalVCPUs ||
		c.TotalMemoryMiB < 256 || c.TotalMemoryMiB > 16*1024*1024 || c.AvailableMemoryMiB < 0 || c.AvailableMemoryMiB > c.TotalMemoryMiB ||
		c.TotalDiskGiB < 1 || c.TotalDiskGiB > 10_000_000 || c.AvailableDiskGiB < 0 || c.AvailableDiskGiB > c.TotalDiskGiB {
		return ErrInvalidInput
	}
	return nil
}
