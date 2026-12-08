// Package images manages tenant-owned machine images and immutable versions.
package images

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"
)

var (
	ErrInvalidInput   = errors.New("invalid image input")
	ErrNotFound       = errors.New("image or image version not found")
	ErrForbidden      = errors.New("image operation is not permitted")
	ErrConflict       = errors.New("image or version already exists or state is invalid")
	ErrNotConfigured  = errors.New("image catalogue is not configured")
	ErrBlobNotFound   = errors.New("image blob is not present in the image store")
	ErrDigestMismatch = errors.New("image blob digest or size does not match the registered version")
)

const (
	VersionDraft      = "draft"
	VersionPublished  = "published"
	VersionDeprecated = "deprecated"
	FormatQCOW2       = "qcow2"
)

var (
	uuidPattern    = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89aAbB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)
	slugPattern    = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	namePattern    = regexp.MustCompile(`^[^\x00-\x1f\x7f]{1,128}$`)
	versionPattern = regexp.MustCompile(`^v?(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})(?:-[A-Za-z0-9.-]{1,32})?$`)
	digestPattern  = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

const maxImageSizeBytes int64 = 200 * 1024 * 1024 * 1024

type CreateInput struct {
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	Description string `json:"description,omitempty"`
}

type RegisterVersionInput struct {
	Version        string `json:"version"`
	Format         string `json:"format"`
	Architecture   string `json:"architecture"`
	MinimumDiskGiB int64  `json:"minimum_disk_gib"`
	SizeBytes      int64  `json:"size_bytes"`
	SHA256Digest   string `json:"sha256_digest"`
}

type Image struct {
	ID              string    `json:"id"`
	OrganizationID  string    `json:"organization_id"`
	Name            string    `json:"name"`
	Slug            string    `json:"slug"`
	Description     string    `json:"description"`
	CreatedByUserID string    `json:"created_by_user_id"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	Versions        []Version `json:"versions,omitempty"`
}

type Version struct {
	ID              string     `json:"id"`
	ImageID         string     `json:"image_id"`
	OrganizationID  string     `json:"organization_id"`
	Version         string     `json:"version"`
	Format          string     `json:"format"`
	Architecture    string     `json:"architecture"`
	MinimumDiskGiB  int64      `json:"minimum_disk_gib"`
	SizeBytes       int64      `json:"size_bytes"`
	SHA256Digest    string     `json:"sha256_digest"`
	Status          string     `json:"status"`
	CreatedByUserID string     `json:"created_by_user_id"`
	CreatedAt       time.Time  `json:"created_at"`
	PublishedAt     *time.Time `json:"published_at,omitempty"`
	DeprecatedAt    *time.Time `json:"deprecated_at,omitempty"`
}

type BlobInfo struct {
	SHA256Digest string `json:"sha256_digest"`
	SizeBytes    int64  `json:"size_bytes"`
}

type Repository interface {
	Create(context.Context, string, string, CreateInput) (Image, error)
	List(context.Context, string, string) ([]Image, error)
	Get(context.Context, string, string, string) (Image, error)
	RegisterVersion(context.Context, string, string, string, RegisterVersionInput) (Version, error)
	GetVersion(context.Context, string, string, string, string) (Version, error)
	ChangeVersionStatus(context.Context, string, string, string, string, string) (Version, error)
}

type BlobStore interface {
	Inspect(context.Context, string) (BlobInfo, error)
}

type Application interface {
	Create(context.Context, string, string, CreateInput) (Image, error)
	List(context.Context, string, string) ([]Image, error)
	Get(context.Context, string, string, string) (Image, error)
	RegisterVersion(context.Context, string, string, string, RegisterVersionInput) (Version, error)
	PublishVersion(context.Context, string, string, string, string) (Version, error)
	DeprecateVersion(context.Context, string, string, string, string) (Version, error)
}

func ValidateDigest(digest string) bool {
	return digestPattern.MatchString(digest)
}

func ValidateScope(userID, organizationID string) error {
	if !uuidPattern.MatchString(userID) || !uuidPattern.MatchString(organizationID) {
		return ErrInvalidInput
	}
	return nil
}

func ValidateCreate(input CreateInput) error {
	if input.Name != strings.TrimSpace(input.Name) || input.Slug != strings.TrimSpace(input.Slug) || input.Description != strings.TrimSpace(input.Description) ||
		!namePattern.MatchString(input.Name) || !slugPattern.MatchString(input.Slug) || len(input.Description) > 1024 {
		return ErrInvalidInput
	}
	return nil
}

func ValidateRegisterVersion(input RegisterVersionInput) error {
	if input.Version != strings.TrimSpace(input.Version) || input.SHA256Digest != strings.ToLower(strings.TrimSpace(input.SHA256Digest)) ||
		!versionPattern.MatchString(input.Version) || input.Format != FormatQCOW2 ||
		(input.Architecture != "x86_64" && input.Architecture != "aarch64") ||
		input.MinimumDiskGiB < 1 || input.MinimumDiskGiB > 10000 || input.SizeBytes < 4 || input.SizeBytes > maxImageSizeBytes ||
		!digestPattern.MatchString(input.SHA256Digest) {
		return ErrInvalidInput
	}
	return nil
}

func ValidateStatusTransition(from, to string) error {
	if (from == VersionDraft && to == VersionPublished) || (from == VersionPublished && to == VersionDeprecated) {
		return nil
	}
	return ErrConflict
}
