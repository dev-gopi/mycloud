package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/dev-gopi/mycloud/internal/modules/images"
)

func TestValidateAgentURL(t *testing.T) {
	valid, err := validateAgentURL("https://host.example.internal:9443")
	if err != nil || valid.Hostname() != "host.example.internal" {
		t.Fatalf("valid host-agent URL rejected: url=%v err=%v", valid, err)
	}
	cases := []string{
		"http://host.example.internal:9443",
		"https://user:secret@host.example.internal:9443",
		"https://host.example.internal:9443/v1",
		"https://host.example.internal:9443?token=secret",
		"https://host.example.internal:9443#fragment",
	}
	for _, raw := range cases {
		if _, err := validateAgentURL(raw); err == nil {
			t.Errorf("unsafe agent URL accepted: %s", raw)
		}
	}
}

func TestDistributeStreamsImageAndSkipsExistingIdenticalObject(t *testing.T) {
	payload := append([]byte("QFI\xfb"), []byte("distribution-client-test")...)
	digestBytes := sha256.Sum256(payload)
	digest := hex.EncodeToString(digestBytes[:])
	blob := images.BlobInfo{SHA256Digest: digest, SizeBytes: int64(len(payload))}
	filePath := filepath.Join(t.TempDir(), "blob.qcow2")
	if err := os.WriteFile(filePath, payload, 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(filePath)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	var installed []byte
	putCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/images/"+digest {
			t.Fatalf("unexpected image endpoint %s", r.URL.Path)
		}
		switch r.Method {
		case http.MethodHead:
			if installed == nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(installed)))
			w.Header().Set("ETag", `"`+digest+`"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			putCount++
			if r.ContentLength != int64(len(payload)) || r.Header.Get("Content-Type") != "application/octet-stream" {
				t.Errorf("unexpected image request content metadata")
			}
			var readErr error
			installed, readErr = io.ReadAll(r.Body)
			if readErr != nil {
				t.Errorf("read streamed image: %v", readErr)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"sha256_digest": digest, "size_bytes": len(installed)})
		default:
			t.Errorf("unexpected method %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()

	target, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := server.Client()
	result, err := distribute(context.Background(), client, target, file, blob)
	if err != nil {
		t.Fatalf("distribute image: %v", err)
	}
	if result != blob || string(installed) != string(payload) || putCount != 1 {
		t.Fatalf("unexpected first distribution result=%+v uploaded=%d putCount=%d", result, len(installed), putCount)
	}
	result, err = distribute(context.Background(), client, target, file, blob)
	if err != nil {
		t.Fatalf("repeat distribution: %v", err)
	}
	if result != blob || putCount != 1 {
		t.Fatalf("identical host image should not be uploaded again: result=%+v putCount=%d", result, putCount)
	}
}

func TestValidServerName(t *testing.T) {
	for _, value := range []string{"localhost", "host.example.internal", "compute-01.example.internal", "127.0.0.1", "2001:db8::1"} {
		if !validServerName(value) {
			t.Errorf("expected valid TLS server name %q", value)
		}
	}
	for _, value := range []string{"", "-host.example", "host-.example", "host..example", "host_name.example", "host.example.", strings.Repeat("a", 64) + ".example", strings.Repeat("a", 254)} {
		if validServerName(value) {
			t.Errorf("invalid TLS server name accepted: %q", value)
		}
	}
}
