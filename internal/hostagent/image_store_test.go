package hostagent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestImageStoreInstallsVerifiesAndDeduplicates(t *testing.T) {
	root := t.TempDir()
	store, err := NewImageStore(filepath.Join(root, "images"))
	if err != nil {
		t.Fatal(err)
	}
	payload := append([]byte("QFI\xfb"), []byte("verified-image-content")...)
	digestBytes := sha256.Sum256(payload)
	digest := hex.EncodeToString(digestBytes[:])

	installed, err := store.Install(context.Background(), digest, int64(len(payload)), bytesReader(payload))
	if err != nil {
		t.Fatalf("install image: %v", err)
	}
	if installed.SHA256Digest != digest || installed.SizeBytes != int64(len(payload)) || installed.AlreadyPresent {
		t.Fatalf("unexpected install result: %+v", installed)
	}
	verified, err := store.Inspect(context.Background(), digest)
	if err != nil || verified.SHA256Digest != digest || verified.SizeBytes != int64(len(payload)) {
		t.Fatalf("inspect installed image: result=%+v err=%v", verified, err)
	}
	again, err := store.Install(context.Background(), digest, int64(len(payload)), bytesReader(payload))
	if err != nil || !again.AlreadyPresent {
		t.Fatalf("repeat install should be idempotent: result=%+v err=%v", again, err)
	}
}

func TestImageStoreRejectsWrongDigestSizeAndFormat(t *testing.T) {
	store, err := NewImageStore(filepath.Join(t.TempDir(), "images"))
	if err != nil {
		t.Fatal(err)
	}
	payload := append([]byte("QFI\xfb"), []byte("image-data")...)
	digestBytes := sha256.Sum256(payload)
	digest := hex.EncodeToString(digestBytes[:])
	wrongDigest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if _, err := store.Install(context.Background(), wrongDigest, int64(len(payload)), bytesReader(payload)); !errors.Is(err, ErrImageDigestMismatch) {
		t.Fatalf("wrong digest should be rejected, got %v", err)
	}
	if _, err := store.Install(context.Background(), digest, int64(len(payload)-1), bytesReader(payload)); !errors.Is(err, ErrImageDigestMismatch) {
		t.Fatalf("wrong size should be rejected, got %v", err)
	}
	if _, err := store.Install(context.Background(), digest, int64(len(payload)), bytesReader([]byte("not-qcow2-data"))); !errors.Is(err, ErrImageDigestMismatch) {
		t.Fatalf("wrong content digest should be rejected, got %v", err)
	}
	invalidFormat := append([]byte("NOPE"), payload[4:]...)
	invalidDigestBytes := sha256.Sum256(invalidFormat)
	invalidDigest := hex.EncodeToString(invalidDigestBytes[:])
	if _, err := store.Install(context.Background(), invalidDigest, int64(len(invalidFormat)), bytesReader(invalidFormat)); !errors.Is(err, ErrImageInvalid) {
		t.Fatalf("wrong file format should be rejected, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(store.root, digest+".qcow2")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed transfer must not leave a final blob, stat err=%v", err)
	}
}

func TestImageStoreRejectsSymlinkDirectoryAndBlob(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(root, "outside")
	if err := os.Mkdir(outside, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if _, err := NewImageStore(link); err == nil {
		t.Fatal("symlink image directory must be rejected")
	}
	store, err := NewImageStore(filepath.Join(root, "store"))
	if err != nil {
		t.Fatal(err)
	}
	digest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if err := os.Symlink(filepath.Join(outside, "escape.qcow2"), filepath.Join(store.root, digest+".qcow2")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Inspect(context.Background(), digest); !errors.Is(err, ErrImageInvalid) {
		t.Fatalf("symlink image blob must be rejected, got %v", err)
	}
}

type byteReader struct{ data []byte }

func bytesReader(data []byte) *byteReader { return &byteReader{data: append([]byte(nil), data...)} }

func (r *byteReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}
