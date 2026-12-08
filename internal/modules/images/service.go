package images

import (
	"context"
	"errors"
)

type Service struct {
	repository Repository
	blobs      BlobStore
}

func NewService(repository Repository, blobs BlobStore) *Service {
	return &Service{repository: repository, blobs: blobs}
}

func (s *Service) Create(ctx context.Context, userID, organizationID string, input CreateInput) (Image, error) {
	if s == nil || s.repository == nil {
		return Image{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID) != nil || ValidateCreate(input) != nil {
		return Image{}, ErrInvalidInput
	}
	return s.repository.Create(ctx, userID, organizationID, input)
}

func (s *Service) List(ctx context.Context, userID, organizationID string) ([]Image, error) {
	if s == nil || s.repository == nil {
		return nil, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID) != nil {
		return nil, ErrInvalidInput
	}
	return s.repository.List(ctx, userID, organizationID)
}

func (s *Service) Get(ctx context.Context, userID, organizationID, imageID string) (Image, error) {
	if s == nil || s.repository == nil {
		return Image{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID) != nil || !uuidPattern.MatchString(imageID) {
		return Image{}, ErrInvalidInput
	}
	return s.repository.Get(ctx, userID, organizationID, imageID)
}

func (s *Service) RegisterVersion(ctx context.Context, userID, organizationID, imageID string, input RegisterVersionInput) (Version, error) {
	if s == nil || s.repository == nil || s.blobs == nil {
		return Version{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID) != nil || !uuidPattern.MatchString(imageID) || ValidateRegisterVersion(input) != nil {
		return Version{}, ErrInvalidInput
	}
	blob, err := s.blobs.Inspect(ctx, input.SHA256Digest)
	if err != nil {
		return Version{}, err
	}
	if blob.SizeBytes != input.SizeBytes || blob.SHA256Digest != input.SHA256Digest {
		return Version{}, ErrDigestMismatch
	}
	return s.repository.RegisterVersion(ctx, userID, organizationID, imageID, input)
}

func (s *Service) PublishVersion(ctx context.Context, userID, organizationID, imageID, versionID string) (Version, error) {
	if s == nil || s.repository == nil || s.blobs == nil {
		return Version{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID) != nil || !uuidPattern.MatchString(imageID) || !uuidPattern.MatchString(versionID) {
		return Version{}, ErrInvalidInput
	}
	version, err := s.repository.GetVersion(ctx, userID, organizationID, imageID, versionID)
	if err != nil {
		return Version{}, err
	}
	if version.Status != VersionDraft {
		return Version{}, ErrConflict
	}
	blob, err := s.blobs.Inspect(ctx, version.SHA256Digest)
	if err != nil {
		return Version{}, err
	}
	if blob.SizeBytes != version.SizeBytes || blob.SHA256Digest != version.SHA256Digest {
		return Version{}, ErrDigestMismatch
	}
	return s.repository.ChangeVersionStatus(ctx, userID, organizationID, imageID, versionID, VersionPublished)
}

func (s *Service) DeprecateVersion(ctx context.Context, userID, organizationID, imageID, versionID string) (Version, error) {
	if s == nil || s.repository == nil {
		return Version{}, ErrNotConfigured
	}
	if ValidateScope(userID, organizationID) != nil || !uuidPattern.MatchString(imageID) || !uuidPattern.MatchString(versionID) {
		return Version{}, ErrInvalidInput
	}
	return s.repository.ChangeVersionStatus(ctx, userID, organizationID, imageID, versionID, VersionDeprecated)
}

func IsClientError(err error) bool {
	return errors.Is(err, ErrInvalidInput) || errors.Is(err, ErrConflict) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) || errors.Is(err, ErrBlobNotFound) || errors.Is(err, ErrDigestMismatch)
}

var _ Application = (*Service)(nil)
