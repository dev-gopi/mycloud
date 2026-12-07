package provisioning

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	defaultAgentTimeout = 5 * time.Minute
	maxAgentResponse    = 64 << 10
)

var libvirtExternalIDPattern = regexp.MustCompile(`^libvirt://mc-[0-9a-f]{32}$`)

type LibvirtAgentConfig struct {
	Enabled        bool
	AgentURL       string
	Region         string
	CAFile         string
	ClientCertFile string
	ClientKeyFile  string
	ServerName     string
	Timeout        time.Duration
}

func LoadLibvirtAgentConfig() (LibvirtAgentConfig, error) {
	cfg := LibvirtAgentConfig{
		Enabled:        strings.EqualFold(strings.TrimSpace(os.Getenv("LIBVIRT_AGENT_ENABLED")), "true"),
		AgentURL:       strings.TrimSpace(os.Getenv("LIBVIRT_AGENT_URL")),
		Region:         strings.TrimSpace(os.Getenv("LIBVIRT_REGION")),
		CAFile:         strings.TrimSpace(os.Getenv("LIBVIRT_CA_FILE")),
		ClientCertFile: strings.TrimSpace(os.Getenv("LIBVIRT_CLIENT_CERT_FILE")),
		ClientKeyFile:  strings.TrimSpace(os.Getenv("LIBVIRT_CLIENT_KEY_FILE")),
		ServerName:     strings.TrimSpace(os.Getenv("LIBVIRT_SERVER_NAME")),
		Timeout:        defaultAgentTimeout,
	}
	if raw := strings.TrimSpace(os.Getenv("LIBVIRT_HTTP_TIMEOUT")); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil {
			return LibvirtAgentConfig{}, fmt.Errorf("parse LIBVIRT_HTTP_TIMEOUT: %w", err)
		}
		cfg.Timeout = parsed
	}
	if !cfg.Enabled {
		return cfg, nil
	}
	if err := cfg.Validate(); err != nil {
		return LibvirtAgentConfig{}, err
	}
	return cfg, nil
}

func (c LibvirtAgentConfig) Validate() error {
	if !c.Enabled {
		return nil
	}
	u, err := url.Parse(c.AgentURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return fmt.Errorf("LIBVIRT_AGENT_URL must be an HTTPS origin without userinfo, query, fragment, or path")
	}
	if c.Region == "" || c.CAFile == "" || c.ClientCertFile == "" || c.ClientKeyFile == "" {
		return fmt.Errorf("LIBVIRT_REGION, LIBVIRT_CA_FILE, LIBVIRT_CLIENT_CERT_FILE, and LIBVIRT_CLIENT_KEY_FILE are required when LIBVIRT_AGENT_ENABLED=true")
	}
	if c.Timeout < 5*time.Second || c.Timeout > 30*time.Minute {
		return fmt.Errorf("LIBVIRT_HTTP_TIMEOUT must be between 5s and 30m")
	}
	return nil
}

type LibvirtProvider struct {
	endpoint string
	region   string
	client   *http.Client
}

type agentResponse struct {
	ExternalResourceID string `json:"external_resource_id,omitempty"`
	Error              string `json:"error,omitempty"`
	Permanent          bool   `json:"permanent,omitempty"`
}

func NewLibvirtProvider(cfg LibvirtAgentConfig) (*LibvirtProvider, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if !cfg.Enabled {
		return nil, ErrNotConfigured
	}
	caPEM, err := os.ReadFile(cfg.CAFile)
	if err != nil {
		return nil, fmt.Errorf("read libvirt agent CA: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("LIBVIRT_CA_FILE contains no valid certificates")
	}
	cert, err := tls.LoadX509KeyPair(cfg.ClientCertFile, cfg.ClientKeyFile)
	if err != nil {
		return nil, fmt.Errorf("load libvirt agent client certificate: %w", err)
	}
	serverName := cfg.ServerName
	if serverName == "" {
		u, _ := url.Parse(cfg.AgentURL)
		serverName = u.Hostname()
	}
	transport := &http.Transport{
		Proxy: nil,
		TLSClientConfig: &tls.Config{
			MinVersion:   tls.VersionTLS12,
			RootCAs:      roots,
			Certificates: []tls.Certificate{cert},
			ServerName:   serverName,
		},
		MaxIdleConns:          4,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: cfg.Timeout,
		ExpectContinueTimeout: time.Second,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   cfg.Timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &LibvirtProvider{endpoint: strings.TrimRight(cfg.AgentURL, "/"), region: cfg.Region, client: client}, nil
}

func (p *LibvirtProvider) Provision(ctx context.Context, job Job) (Result, error) {
	if err := p.validateJob(job, "provision"); err != nil {
		return Result{}, PermanentError{Err: err}
	}
	response, err := p.call(ctx, "/v1/provision", job)
	if err != nil {
		return Result{}, err
	}
	externalID := strings.TrimSpace(response.ExternalResourceID)
	if !libvirtExternalIDPattern.MatchString(externalID) {
		return Result{}, PermanentError{Err: errors.New("host agent returned an invalid libvirt external resource ID")}
	}
	return Result{ExternalResourceID: externalID}, nil
}

func (p *LibvirtProvider) Delete(ctx context.Context, job Job) error {
	if err := p.validateJob(job, "delete"); err != nil {
		return PermanentError{Err: err}
	}
	_, err := p.call(ctx, "/v1/delete", job)
	return err
}

func (p *LibvirtProvider) validateJob(job Job, operation string) error {
	if p == nil || p.client == nil {
		return ErrNotConfigured
	}
	if err := ValidateJob(job); err != nil {
		return err
	}
	if job.Operation != operation || job.Payload.Provider != "libvirt" || job.Payload.Region != p.region {
		return fmt.Errorf("job provider, operation, or region does not match configured libvirt agent")
	}
	if job.Payload.ResourceType != "compute.instance" || job.Payload.ResourceKey != "compute.instances" || job.Payload.Quantity != 1 {
		return fmt.Errorf("libvirt adapter only supports quantity-one compute.instance resources")
	}
	return nil
}

func (p *LibvirtProvider) call(ctx context.Context, path string, job Job) (agentResponse, error) {
	body, err := json.Marshal(job)
	if err != nil {
		return agentResponse{}, PermanentError{Err: fmt.Errorf("encode host agent request: %w", err)}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint+path, bytes.NewReader(body))
	if err != nil {
		return agentResponse{}, PermanentError{Err: fmt.Errorf("create host agent request: %w", err)}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Idempotency-Key", job.ID)
	resp, err := p.client.Do(req)
	if err != nil {
		return agentResponse{}, fmt.Errorf("call libvirt host agent: %w", err)
	}
	defer resp.Body.Close()
	limited := io.LimitReader(resp.Body, maxAgentResponse+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return agentResponse{}, fmt.Errorf("read libvirt host agent response: %w", err)
	}
	if len(data) > maxAgentResponse {
		return agentResponse{}, errors.New("libvirt host agent response exceeds size limit")
	}
	var result agentResponse
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &result); err != nil {
			return agentResponse{}, fmt.Errorf("decode libvirt host agent response: %w", err)
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := result.Error
		if message == "" {
			message = fmt.Sprintf("host agent returned HTTP %d", resp.StatusCode)
		}
		if result.Permanent || (resp.StatusCode >= 300 && resp.StatusCode < 400) || (resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests) {
			return agentResponse{}, PermanentError{Err: errors.New(message)}
		}
		return agentResponse{}, fmt.Errorf("%s", message)
	}
	return result, nil
}
