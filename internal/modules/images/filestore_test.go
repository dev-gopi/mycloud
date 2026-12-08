package images

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestFileStoreImportsAndVerifiesContentAddressedImage(t *testing.T) {
	root := t.TempDir()
	store, err := NewFileStore(filepath.Join(root, "store"))
	if err != nil {
		t.Fatal(err)
	}
	payload := append([]byte("QFI\xfb"), []byte("test-qcow2-payload")...)
	source := filepath.Join(root, "ubuntu.qcow2")
	if err := os.WriteFile(source, payload, 0600); err != nil {
		t.Fatal(err)
	}
	blob, err := store.Import(context.Background(), source)
	if err != nil {
		t.Fatalf("import image: %v", err)
	}
	wantDigest := sha256.Sum256(payload)
	if blob.SHA256Digest != hex.EncodeToString(wantDigest[:]) || blob.SizeBytes != int64(len(payload)) {
		t.Fatalf("unexpected imported blob: %+v", blob)
	}
	verified, err := store.Inspect(context.Background(), blob.SHA256Digest)
	if err != nil {
		t.Fatalf("inspect imported image: %v", err)
	}
	if verified != blob {
		t.Fatalf("verified blob = %+v, want %+v", verified, blob)
	}
	second, err := store.Import(context.Background(), source)
	if err != nil {
		t.Fatalf("repeat import: %v", err)
	}
	if second != blob {
		t.Fatalf("repeat import = %+v, want %+v", second, blob)
	}
}

func TestFileStoreRejectsNonQCOW2AndSymlinkBlob(t *testing.T) {
	root := t.TempDir()
	store, err := NewFileStore(filepath.Join(root, "store"))
	if err != nil {
		t.Fatal(err)
	}
	nonImage := filepath.Join(root, "not-an-image")
	if err := os.WriteFile(nonImage, []byte("not qcow2"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Import(context.Background(), nonImage); err == nil {
		t.Fatal("non-QCOW2 source was accepted")
	}
	digest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	outside := filepath.Join(root, "outside.qcow2")
	if err := os.WriteFile(outside, append([]byte("QFI\xfb"), []byte("outside")...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "store", digest+".qcow2")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Inspect(context.Background(), digest); err == nil {
		t.Fatal("symlink blob was accepted")
	}
}

func TestFileStoreDoesNotInstallBlobWhenValidationFails(t *testing.T) {
	root := t.TempDir()
	store, err := NewFileStore(filepath.Join(root, "store"))
	if err != nil {
		t.Fatal(err)
	}
	payload := append([]byte("QFI\xfb"), []byte("invalid-for-validator")...)
	source := filepath.Join(root, "candidate.qcow2")
	if err := os.WriteFile(source, payload, 0600); err != nil {
		t.Fatal(err)
	}
	validated := false
	blob, err := store.ImportValidated(context.Background(), source, func(_ context.Context, temporaryPath string) error {
		validated = true
		copied, readErr := os.ReadFile(temporaryPath)
		if readErr != nil {
			return readErr
		}
		if string(copied) != string(payload) {
			t.Fatal("validator did not receive the copied source bytes")
		}
		return os.ErrInvalid
	})
	if err == nil {
		t.Fatal("image was installed even though validation failed")
	}
	if !validated {
		t.Fatal("image validator was not called")
	}
	if blob != (BlobInfo{}) {
		t.Fatalf("failed import returned blob metadata: %+v", blob)
	}
}

func TestFileStoreOpenVerifiedReturnsSeekedVerifiedFile(t *testing.T) {
	root := t.TempDir()
	store, err := NewFileStore(filepath.Join(root, "store"))
	if err != nil {
		t.Fatal(err)
	}
	payload := append([]byte("QFI\xfb"), []byte("open-verified-image")...)
	source := filepath.Join(root, "image.qcow2")
	if err := os.WriteFile(source, payload, 0600); err != nil {
		t.Fatal(err)
	}
	blob, err := store.Import(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	file, opened, err := store.OpenVerified(context.Background(), blob.SHA256Digest)
	if err != nil {
		t.Fatalf("open verified image: %v", err)
	}
	defer file.Close()
	if opened != blob {
		t.Fatalf("opened image metadata=%+v want %+v", opened, blob)
	}
	readBack, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(readBack) != string(payload) {
		t.Fatal("verified image content changed")
	}
}
