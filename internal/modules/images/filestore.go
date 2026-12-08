package images

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// FileStore keeps imported image blobs under their SHA-256 digest. The digest
// is the object name, so versions cannot overwrite one another.
type FileStore struct{ root string }

func NewFileStore(root string) (*FileStore, error) {
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("image store directory is required")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve image store directory: %w", err)
	}
	if err := os.MkdirAll(absolute, 0750); err != nil {
		return nil, fmt.Errorf("create image store directory: %w", err)
	}
	info, err := os.Lstat(absolute)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, fmt.Errorf("image store path must be a real directory, not a symlink")
	}
	if err := os.Chmod(absolute, 0750); err != nil {
		return nil, fmt.Errorf("secure image store directory permissions: %w", err)
	}
	return &FileStore{root: absolute}, nil
}

// Import copies a local QCOW2 image into the content-addressed store and
// returns the digest and byte size. The source is never modified.
func (s *FileStore) Import(ctx context.Context, sourcePath string) (BlobInfo, error) {
	return s.ImportValidated(ctx, sourcePath, nil)
}

// ImportValidated copies a QCOW2 file to a temporary object, validates those
// exact copied bytes, and only then installs the object under its SHA-256 name.
// The validator runs after the copy to avoid validating one source file and
// accidentally storing different bytes if the source changes concurrently.
func (s *FileStore) ImportValidated(ctx context.Context, sourcePath string, validate func(context.Context, string) error) (BlobInfo, error) {
	if s == nil || s.root == "" {
		return BlobInfo{}, ErrNotConfigured
	}
	if strings.TrimSpace(sourcePath) == "" {
		return BlobInfo{}, ErrInvalidInput
	}
	source, err := os.Open(sourcePath)
	if err != nil {
		return BlobInfo{}, fmt.Errorf("open source image: %w", err)
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() < 4 || info.Size() > maxImageSizeBytes {
		return BlobInfo{}, ErrInvalidInput
	}
	magic := make([]byte, 4)
	if _, err := io.ReadFull(source, magic); err != nil || string(magic) != "QFI\xfb" {
		return BlobInfo{}, fmt.Errorf("source file does not have a QCOW2 header")
	}
	if _, err := source.Seek(0, io.SeekStart); err != nil {
		return BlobInfo{}, err
	}
	temporary, err := os.CreateTemp(s.root, ".image-import-*.tmp")
	if err != nil {
		return BlobInfo{}, fmt.Errorf("create temporary image blob: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0640); err != nil {
		_ = temporary.Close()
		return BlobInfo{}, err
	}
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(temporary, hasher), contextReader{ctx: ctx, reader: source})
	if copyErr != nil {
		_ = temporary.Close()
		return BlobInfo{}, fmt.Errorf("copy image into store: %w", copyErr)
	}
	if written != info.Size() {
		_ = temporary.Close()
		return BlobInfo{}, fmt.Errorf("source image changed while importing")
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return BlobInfo{}, fmt.Errorf("sync imported image: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return BlobInfo{}, err
	}
	if validate != nil {
		if err := validate(ctx, temporaryPath); err != nil {
			return BlobInfo{}, fmt.Errorf("validate copied image before publishing to the store: %w", err)
		}
	}
	digest := hex.EncodeToString(hasher.Sum(nil))
	destination := filepath.Join(s.root, digest+".qcow2")
	if existing, err := s.Inspect(ctx, digest); err == nil {
		if existing.SizeBytes != written {
			return BlobInfo{}, ErrDigestMismatch
		}
		return existing, nil
	} else if !errors.Is(err, ErrBlobNotFound) {
		return BlobInfo{}, err
	}
	if err := os.Rename(temporaryPath, destination); err != nil {
		if existing, inspectErr := s.Inspect(ctx, digest); inspectErr == nil && existing.SizeBytes == written {
			return existing, nil
		}
		return BlobInfo{}, fmt.Errorf("install content-addressed image: %w", err)
	}
	directory, err := os.Open(s.root)
	if err != nil {
		return BlobInfo{}, fmt.Errorf("open image store directory for sync: %w", err)
	}
	if err := directory.Sync(); err != nil {
		_ = directory.Close()
		return BlobInfo{}, fmt.Errorf("sync image store directory: %w", err)
	}
	if err := directory.Close(); err != nil {
		return BlobInfo{}, fmt.Errorf("close image store directory: %w", err)
	}
	return BlobInfo{SHA256Digest: digest, SizeBytes: written}, nil
}

func (s *FileStore) Inspect(ctx context.Context, digest string) (BlobInfo, error) {
	if s == nil || s.root == "" {
		return BlobInfo{}, ErrNotConfigured
	}
	if !digestPattern.MatchString(digest) {
		return BlobInfo{}, ErrInvalidInput
	}
	path := filepath.Join(s.root, digest+".qcow2")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return BlobInfo{}, ErrBlobNotFound
	}
	if err != nil {
		return BlobInfo{}, fmt.Errorf("inspect image blob: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() < 4 || info.Size() > maxImageSizeBytes {
		return BlobInfo{}, ErrInvalidInput
	}
	file, err := os.Open(path)
	if err != nil {
		return BlobInfo{}, fmt.Errorf("open image blob: %w", err)
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) || openedInfo.Size() < 4 || openedInfo.Size() > maxImageSizeBytes {
		return BlobInfo{}, ErrInvalidInput
	}
	magic := make([]byte, 4)
	if _, err := io.ReadFull(file, magic); err != nil || string(magic) != "QFI\xfb" {
		return BlobInfo{}, ErrInvalidInput
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return BlobInfo{}, err
	}
	hasher := sha256.New()
	if _, err := io.Copy(hasher, contextReader{ctx: ctx, reader: file}); err != nil {
		return BlobInfo{}, fmt.Errorf("calculate image digest: %w", err)
	}
	actual := hex.EncodeToString(hasher.Sum(nil))
	if actual != digest {
		return BlobInfo{}, ErrDigestMismatch
	}
	return BlobInfo{SHA256Digest: actual, SizeBytes: openedInfo.Size()}, nil
}

// OpenVerified opens the content-addressed image after verifying its bytes.
// The returned file is positioned at the start so callers can stream the same
// opened object without a path-based time-of-check/time-of-use race.
func (s *FileStore) OpenVerified(ctx context.Context, digest string) (*os.File, BlobInfo, error) {
	if s == nil || s.root == "" {
		return nil, BlobInfo{}, ErrNotConfigured
	}
	if !digestPattern.MatchString(digest) {
		return nil, BlobInfo{}, ErrInvalidInput
	}
	path := filepath.Join(s.root, digest+".qcow2")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, BlobInfo{}, ErrBlobNotFound
	}
	if err != nil {
		return nil, BlobInfo{}, fmt.Errorf("inspect image blob: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() < 4 || info.Size() > maxImageSizeBytes {
		return nil, BlobInfo{}, ErrInvalidInput
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, BlobInfo{}, fmt.Errorf("open image blob: %w", err)
	}
	openedInfo, err := file.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) || openedInfo.Size() < 4 || openedInfo.Size() > maxImageSizeBytes {
		_ = file.Close()
		return nil, BlobInfo{}, ErrInvalidInput
	}
	closeOnError := true
	defer func() {
		if closeOnError {
			_ = file.Close()
		}
	}()
	magic := make([]byte, 4)
	if _, err := io.ReadFull(file, magic); err != nil || string(magic) != "QFI\xfb" {
		return nil, BlobInfo{}, ErrInvalidInput
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, BlobInfo{}, err
	}
	hasher := sha256.New()
	if _, err := io.Copy(hasher, contextReader{ctx: ctx, reader: file}); err != nil {
		return nil, BlobInfo{}, fmt.Errorf("calculate image digest: %w", err)
	}
	actual := hex.EncodeToString(hasher.Sum(nil))
	if actual != digest {
		return nil, BlobInfo{}, ErrDigestMismatch
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, BlobInfo{}, err
	}
	closeOnError = false
	return file, BlobInfo{SHA256Digest: actual, SizeBytes: openedInfo.Size()}, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	select {
	case <-r.ctx.Done():
		return 0, r.ctx.Err()
	default:
		return r.reader.Read(buffer)
	}
}
