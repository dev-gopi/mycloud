// Command image-distribute streams one verified image-store object to a host agent.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/images"
)

const maxResponseBytes = 8 << 10

var serverNamePattern = regexp.MustCompile(`(?i)^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)(?:\.(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?))*$`)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("mycloud-image-distribute", flag.ContinueOnError)
	flags.SetOutput(stderr)
	digest := flags.String("digest", "", "SHA-256 digest of the image-store object")
	agentURL := flags.String("agent-url", "", "HTTPS origin of the target host agent")
	serverName := flags.String("server-name", "", "TLS server name; defaults to the agent URL hostname")
	storeDir := flags.String("store-dir", envOr("IMAGE_STORE_DIR", ".dev/image-store"), "control-plane content-addressed image store")
	caFile := flags.String("ca-file", strings.TrimSpace(os.Getenv("LIBVIRT_CA_FILE")), "CA bundle used to verify the host agent")
	certFile := flags.String("client-cert-file", strings.TrimSpace(os.Getenv("LIBVIRT_CLIENT_CERT_FILE")), "mTLS client certificate")
	keyFile := flags.String("client-key-file", strings.TrimSpace(os.Getenv("LIBVIRT_CLIENT_KEY_FILE")), "mTLS client private key")
	timeout := flags.Duration("timeout", 45*time.Minute, "maximum transfer duration")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	if !images.ValidateDigest(*digest) {
		return fmt.Errorf("--digest must be 64 lowercase hexadecimal characters")
	}
	parsedURL, err := validateAgentURL(*agentURL)
	if err != nil {
		return err
	}
	if *serverName == "" {
		*serverName = parsedURL.Hostname()
	}
	if !validServerName(*serverName) {
		return fmt.Errorf("--server-name must be a valid DNS name or IP address")
	}
	if *timeout < time.Minute || *timeout > 4*time.Hour {
		return fmt.Errorf("--timeout must be between 1m and 4h")
	}
	store, err := images.NewFileStore(*storeDir)
	if err != nil {
		return err
	}
	file, blob, err := store.OpenVerified(ctx, *digest)
	if err != nil {
		return fmt.Errorf("open verified image from local store: %w", err)
	}
	defer file.Close()

	client, err := newMTLSClient(*caFile, *certFile, *keyFile, *serverName, *timeout)
	if err != nil {
		return err
	}
	transferCtx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	installed, err := distribute(transferCtx, client, parsedURL, file, blob)
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(installed)
}

func validateAgentURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, fmt.Errorf("--agent-url must be an HTTPS origin without userinfo, path, query or fragment")
	}
	return u, nil
}

func validServerName(value string) bool {
	if len(value) == 0 || len(value) > 253 {
		return false
	}
	return net.ParseIP(value) != nil || serverNamePattern.MatchString(value)
}

func newMTLSClient(caFile, certFile, keyFile, serverName string, timeout time.Duration) (*http.Client, error) {
	if caFile == "" || certFile == "" || keyFile == "" {
		return nil, fmt.Errorf("mTLS requires --ca-file, --client-cert-file and --client-key-file (or their LIBVIRT_* environment variables)")
	}
	caPEM, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("read host-agent CA file: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("host-agent CA file contains no valid certificates")
	}
	certificate, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load host-agent client certificate: %w", err)
	}
	transport := &http.Transport{
		Proxy: nil,
		TLSClientConfig: &tls.Config{
			MinVersion:   tls.VersionTLS12,
			RootCAs:      roots,
			Certificates: []tls.Certificate{certificate},
			ServerName:   serverName,
		},
		MaxIdleConns: 2, MaxIdleConnsPerHost: 1, IdleConnTimeout: 60 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

func distribute(ctx context.Context, client *http.Client, target *url.URL, file *os.File, blob images.BlobInfo) (images.BlobInfo, error) {
	endpoint := strings.TrimRight(target.String(), "/") + "/v1/images/" + blob.SHA256Digest
	headRequest, err := http.NewRequestWithContext(ctx, http.MethodHead, endpoint, nil)
	if err != nil {
		return images.BlobInfo{}, fmt.Errorf("create host image status request: %w", err)
	}
	headResponse, err := client.Do(headRequest)
	if err != nil {
		return images.BlobInfo{}, fmt.Errorf("check host image status: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(headResponse.Body, maxResponseBytes))
	_ = headResponse.Body.Close()
	switch headResponse.StatusCode {
	case http.StatusOK:
		if headResponse.Header.Get("ETag") != `"`+blob.SHA256Digest+`"` || headResponse.ContentLength != blob.SizeBytes {
			return images.BlobInfo{}, fmt.Errorf("host reports an image with unexpected digest or size")
		}
		return blob, nil
	case http.StatusNotFound:
		// Continue with a streamed upload.
	default:
		return images.BlobInfo{}, fmt.Errorf("host image status check returned HTTP %d", headResponse.StatusCode)
	}

	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return images.BlobInfo{}, fmt.Errorf("rewind verified image: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, file)
	if err != nil {
		return images.BlobInfo{}, fmt.Errorf("create host image upload request: %w", err)
	}
	request.ContentLength = blob.SizeBytes
	request.Header.Set("Content-Type", "application/octet-stream")
	response, err := client.Do(request)
	if err != nil {
		return images.BlobInfo{}, fmt.Errorf("upload image to host: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated && response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
		return images.BlobInfo{}, fmt.Errorf("host rejected image transfer (HTTP %d): %s", response.StatusCode, strings.TrimSpace(string(body)))
	}
	var installed struct {
		SHA256Digest string `json:"sha256_digest"`
		SizeBytes    int64  `json:"size_bytes"`
	}
	decoder := json.NewDecoder(io.LimitReader(response.Body, maxResponseBytes))
	if err := decoder.Decode(&installed); err != nil {
		return images.BlobInfo{}, fmt.Errorf("decode host image transfer result: %w", err)
	}
	if installed.SHA256Digest != blob.SHA256Digest || installed.SizeBytes != blob.SizeBytes {
		return images.BlobInfo{}, errors.New("host image transfer result does not match the requested image")
	}
	return images.BlobInfo{SHA256Digest: installed.SHA256Digest, SizeBytes: installed.SizeBytes}, nil
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
