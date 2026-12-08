package hostagent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestHTTPHandlerReceivesAndReportsInstalledImage(t *testing.T) {
	cfg := testConfig(t.TempDir())
	journal, err := NewJournal(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHTTPHandler(cfg, &fakeExecutor{}, journal, nil)
	if err != nil {
		t.Fatal(err)
	}
	payload := append([]byte("QFI\xfb"), []byte("host-transfer-test")...)
	digestBytes := sha256.Sum256(payload)
	digest := hex.EncodeToString(digestBytes[:])
	path := "/v1/images/" + digest

	upload := httptest.NewRequest(http.MethodPut, path, strings.NewReader(string(payload)))
	upload.Header.Set("Content-Type", "application/octet-stream")
	upload.ContentLength = int64(len(payload))
	uploadResponse := httptest.NewRecorder()
	handler.ServeHTTP(uploadResponse, upload)
	if uploadResponse.Code != http.StatusCreated {
		t.Fatalf("image upload status=%d body=%s", uploadResponse.Code, uploadResponse.Body.String())
	}
	var installed InstalledImage
	if err := json.Unmarshal(uploadResponse.Body.Bytes(), &installed); err != nil {
		t.Fatal(err)
	}
	if installed.SHA256Digest != digest || installed.SizeBytes != int64(len(payload)) {
		t.Fatalf("unexpected image response: %+v", installed)
	}

	head := httptest.NewRequest(http.MethodHead, path, nil)
	headResponse := httptest.NewRecorder()
	handler.ServeHTTP(headResponse, head)
	if headResponse.Code != http.StatusOK || headResponse.Header().Get("ETag") != `"`+digest+`"` || headResponse.Header().Get("Content-Length") != strconv.FormatInt(int64(len(payload)), 10) {
		t.Fatalf("unexpected image HEAD response: status=%d headers=%v", headResponse.Code, headResponse.Header())
	}

	repeat := httptest.NewRequest(http.MethodPut, path, strings.NewReader(string(payload)))
	repeat.Header.Set("Content-Type", "application/octet-stream")
	repeat.ContentLength = int64(len(payload))
	repeatResponse := httptest.NewRecorder()
	handler.ServeHTTP(repeatResponse, repeat)
	if repeatResponse.Code != http.StatusOK {
		t.Fatalf("repeat upload should be idempotent, status=%d body=%s", repeatResponse.Code, repeatResponse.Body.String())
	}
}

func TestHTTPHandlerRejectsImageDigestMismatchAndUnsupportedMethod(t *testing.T) {
	cfg := testConfig(t.TempDir())
	journal, err := NewJournal(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHTTPHandler(cfg, &fakeExecutor{}, journal, nil)
	if err != nil {
		t.Fatal(err)
	}
	payload := append([]byte("QFI\xfb"), []byte("not-the-digest")...)
	path := "/v1/images/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	request := httptest.NewRequest(http.MethodPut, path, strings.NewReader(string(payload)))
	request.Header.Set("Content-Type", "application/octet-stream")
	request.ContentLength = int64(len(payload))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("wrong digest status=%d body=%s", response.Code, response.Body.String())
	}
	get := httptest.NewRequest(http.MethodGet, path, nil)
	getResponse := httptest.NewRecorder()
	handler.ServeHTTP(getResponse, get)
	if getResponse.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET must not expose image bytes, got status %d", getResponse.Code)
	}
}

func TestHTTPHandlerRejectsAmbiguousImageTransferRequests(t *testing.T) {
	cfg := testConfig(t.TempDir())
	journal, err := NewJournal(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHTTPHandler(cfg, &fakeExecutor{}, journal, nil)
	if err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)
	payload := append([]byte("QFI\xfb"), []byte("not-really-a-disk")...)
	requests := []struct {
		name   string
		path   string
		header string
		value  string
	}{
		{name: "query", path: "/v1/images/" + digest + "?replace=true"},
		{name: "empty query", path: "/v1/images/" + digest + "?"},
		{name: "escaped digest", path: "/v1/images/%61" + digest[1:]},
		{name: "content encoding", path: "/v1/images/" + digest, header: "Content-Encoding", value: "gzip"},
		{name: "partial upload", path: "/v1/images/" + digest, header: "Content-Range", value: "bytes 0-10/100"},
	}
	for _, tc := range requests {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPut, tc.path, strings.NewReader(string(payload)))
			request.Header.Set("Content-Type", "application/octet-stream")
			request.ContentLength = int64(len(payload))
			if tc.header != "" {
				request.Header.Set(tc.header, tc.value)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusBadRequest && response.Code != http.StatusUnsupportedMediaType {
				t.Fatalf("ambiguous image request accepted: status=%d body=%s", response.Code, response.Body.String())
			}
		})
	}
}
