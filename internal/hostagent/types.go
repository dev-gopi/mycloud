package hostagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/dev-gopi/mycloud/internal/modules/provisioning/contract"
)

var (
	ErrNotConfigured = errors.New("host agent is not configured")
	hostUUIDPattern  = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89a-fA-F][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)
	imageNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,120}\.qcow2$`)
)

type ComputeSpec struct {
	VCPUs     int    `json:"vcpus"`
	MemoryMiB int64  `json:"memory_mib"`
	DiskGiB   int64  `json:"disk_gib"`
	Image     string `json:"image"`
	Network   string `json:"network,omitempty"`
}

type resourceMetadata struct {
	Compute ComputeSpec `json:"compute"`
}

type Executor interface {
	Provision(context.Context, contract.Job) (contract.Result, error)
	Delete(context.Context, contract.Job) error
}

func ValidateComputeJob(job contract.Job, operation string) (ComputeSpec, error) {
	if err := contract.ValidateJob(job); err != nil {
		return ComputeSpec{}, contract.PermanentError{Err: err}
	}
	if job.Payload.Quantity != 1 {
		return ComputeSpec{}, contract.PermanentError{Err: fmt.Errorf("libvirt compute.instance resources must have quantity 1")}
	}
	if job.Operation != operation || job.Payload.Provider != "libvirt" || job.Payload.ResourceType != "compute.instance" || job.Payload.ResourceKey != "compute.instances" {
		return ComputeSpec{}, contract.PermanentError{Err: fmt.Errorf("host agent only accepts libvirt compute.instance %s jobs", operation)}
	}
	if !hostUUIDPattern.MatchString(job.ID) || !hostUUIDPattern.MatchString(job.ResourceID) || !hostUUIDPattern.MatchString(job.OrganizationID) || !hostUUIDPattern.MatchString(job.ProjectID) {
		return ComputeSpec{}, contract.PermanentError{Err: fmt.Errorf("job identity fields must be UUIDs")}
	}
	if operation == "delete" {
		return ComputeSpec{}, nil
	}
	var metadata resourceMetadata
	decoder := json.NewDecoder(strings.NewReader(string(job.Payload.Metadata)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&metadata); err != nil {
		return ComputeSpec{}, contract.PermanentError{Err: fmt.Errorf("metadata must contain a valid compute specification: %w", err)}
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return ComputeSpec{}, contract.PermanentError{Err: fmt.Errorf("metadata must contain exactly one JSON object")}
	}
	if metadata.Compute.VCPUs < 1 || metadata.Compute.VCPUs > 64 || metadata.Compute.MemoryMiB < 256 || metadata.Compute.MemoryMiB > 1_048_576 || metadata.Compute.DiskGiB < 1 || metadata.Compute.DiskGiB > 10_000 || !imageNamePattern.MatchString(metadata.Compute.Image) || strings.Contains(metadata.Compute.Image, "..") {
		return ComputeSpec{}, contract.PermanentError{Err: fmt.Errorf("compute specification is outside supported limits")}
	}
	if metadata.Compute.Network != "" && !safeNetworkName.MatchString(metadata.Compute.Network) {
		return ComputeSpec{}, contract.PermanentError{Err: fmt.Errorf("compute network name is invalid")}
	}
	return metadata.Compute, nil
}

func domainName(resourceID string) string {
	return "mc-" + strings.ReplaceAll(strings.ToLower(resourceID), "-", "")
}
