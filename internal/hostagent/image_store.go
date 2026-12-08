package hostagent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

const maxHostImageBytes int64 = 200 * 1024 * 1024 * 1024

var imageDigestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

var (
	ErrImageInvalid        = errors.New("invalid image transfer")
	ErrImageDigestMismatch = errors.New("image transfer digest or size mismatch")
	ErrImageBlobMissing    = errors.New("image is not installed on this host")
)

type InstalledImage struct {
	SHA256Digest   string `json:"sha256_digest"`
	SizeBytes      int64  `json:"size_bytes"`
	AlreadyPresent bool   `json:"already_present,omitempty"`
}

// ImageStore installs immutable QCOW2 objects in the host's configured image
// directory. Files are addressed by their digest, not by caller-supplied names.
type ImageStore struct {
	root string
	mu   sync.Mutex
}

func NewImageStore(root string) (*ImageStore, error) {
	if strings.TrimSpace(root) == "" || !filepath.IsAbs(root) {
		return nil, fmt.Errorf("host image directory must be an absolute path")
	}
	if err := os.MkdirAll(root, 0750); err != nil {
		return nil, fmt.Errorf("create host image directory: %w", err)
	}
	info, err := os.Lstat(root)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, fmt.Errorf("host image directory must be a real directory, not a symlink")
	}
	return &ImageStore{root: root}, nil
}

func (s *ImageStore) Inspect(ctx context.Context, digest string) (InstalledImage, error) {
	if s == nil || s.root == "" {
		return InstalledImage{}, ErrNotConfigured
	}
	if !imageDigestPattern.MatchString(digest) {
		return InstalledImage{}, ErrImageInvalid
	}
	path := filepath.Join(s.root, digest+".qcow2")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return InstalledImage{}, ErrImageBlobMissing
	}
	if err != nil {
		return InstalledImage{}, fmt.Errorf("inspect installed host image: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() < 4 || info.Size() > maxHostImageBytes {
		return InstalledImage{}, ErrImageInvalid
	}
	file, err := os.Open(path)
	if err != nil {
		return InstalledImage{}, fmt.Errorf("open installed host image: %w", err)
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) || openedInfo.Size() < 4 || openedInfo.Size() > maxHostImageBytes {
		return InstalledImage{}, ErrImageInvalid
	}
	magic := make([]byte, 4)
	if _, err := io.ReadFull(file, magic); err != nil || string(magic) != "QFI\xfb" {
		return InstalledImage{}, ErrImageInvalid
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return InstalledImage{}, err
	}
	hasher := sha256.New()
	if _, err := io.Copy(hasher, contextImageReader{ctx: ctx, reader: file}); err != nil {
		return InstalledImage{}, fmt.Errorf("hash installed host image: %w", err)
	}
	actual := hex.EncodeToString(hasher.Sum(nil))
	if actual != digest {
		return InstalledImage{}, ErrImageDigestMismatch
	}
	return InstalledImage{SHA256Digest: actual, SizeBytes: openedInfo.Size()}, nil
}

// Install streams one image to a private temporary file, verifies its exact
// size, QCOW2 magic and SHA-256 digest, then atomically publishes the object.
func (s *ImageStore) Install(ctx context.Context, digest string, expectedSize int64, source io.Reader) (InstalledImage, error) {
	if s == nil || s.root == "" {
		return InstalledImage{}, ErrNotConfigured
	}
	if !imageDigestPattern.MatchString(digest) || expectedSize < 4 || expectedSize > maxHostImageBytes || source == nil {
		return InstalledImage{}, ErrImageInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, err := s.Inspect(ctx, digest); err == nil {
		if existing.SizeBytes != expectedSize {
			return InstalledImage{}, ErrImageDigestMismatch
		}
		existing.AlreadyPresent = true
		return existing, nil
	} else if !errors.Is(err, ErrImageBlobMissing) {
		return InstalledImage{}, err
	}

	temporary, err := os.CreateTemp(s.root, ".image-sync-*.tmp")
	if err != nil {
		return InstalledImage{}, fmt.Errorf("create temporary host image: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0640); err != nil {
		_ = temporary.Close()
		return InstalledImage{}, err
	}
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(temporary, hasher), io.LimitReader(contextImageReader{ctx: ctx, reader: source}, expectedSize+1))
	if copyErr != nil {
		_ = temporary.Close()
		return InstalledImage{}, fmt.Errorf("receive host image: %w", copyErr)
	}
	if written != expectedSize {
		_ = temporary.Close()
		return InstalledImage{}, ErrImageDigestMismatch
	}
	actual := hex.EncodeToString(hasher.Sum(nil))
	if actual != digest {
		_ = temporary.Close()
		return InstalledImage{}, ErrImageDigestMismatch
	}
	if _, err := temporary.Seek(0, io.SeekStart); err != nil {
		_ = temporary.Close()
		return InstalledImage{}, err
	}
	magic := make([]byte, 4)
	if _, err := io.ReadFull(temporary, magic); err != nil || string(magic) != "QFI\xfb" {
		_ = temporary.Close()
		return InstalledImage{}, ErrImageInvalid
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return InstalledImage{}, fmt.Errorf("sync received host image: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return InstalledImage{}, err
	}

	destination := filepath.Join(s.root, digest+".qcow2")
	if err := os.Rename(temporaryPath, destination); err != nil {
		if existing, inspectErr := s.Inspect(ctx, digest); inspectErr == nil && existing.SizeBytes == expectedSize {
			existing.AlreadyPresent = true
			return existing, nil
		}
		return InstalledImage{}, fmt.Errorf("install host image: %w", err)
	}
	directory, err := os.Open(s.root)
	if err != nil {
		return InstalledImage{}, fmt.Errorf("open host image directory: %w", err)
	}
	if err := directory.Sync(); err != nil {
		_ = directory.Close()
		return InstalledImage{}, fmt.Errorf("sync host image directory: %w", err)
	}
	if err := directory.Close(); err != nil {
		return InstalledImage{}, err
	}
	return InstalledImage{SHA256Digest: digest, SizeBytes: written}, nil
}

type contextImageReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextImageReader) Read(buffer []byte) (int, error) {
	select {
	case <-r.ctx.Done():
		return 0, r.ctx.Err()
	default:
		return r.reader.Read(buffer)
	}
}
