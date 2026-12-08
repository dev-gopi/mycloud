package hostagent

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var safeNetworkName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)

type Config struct {
	ListenAddr           string
	Region               string
	ServerCertFile       string
	ServerKeyFile        string
	ClientCAFile         string
	AllowedClientDNS     []string
	StateDir             string
	ImageDir             string
	VolumeDir            string
	NetworkName          string
	LibvirtURI           string
	VirshPath            string
	QEMUImgPath          string
	EmulatorPath         string
	OperationTimeout     time.Duration
	ImageTransferTimeout time.Duration
	MaxConcurrency       int
	ControlPlaneURL      string
	HostID               string
	EnrollmentToken      string
	ControlPlaneCAFile   string
	HeartbeatInterval    time.Duration
	ReservedVCPUs        int
	ReservedMemoryMiB    int64
	ReservedDiskGiB      int64
}

func LoadConfig() (Config, error) {
	cfg := Config{
		ListenAddr:           stringEnv("HOST_AGENT_LISTEN_ADDR", ":9443"),
		Region:               strings.TrimSpace(os.Getenv("HOST_AGENT_REGION")),
		ServerCertFile:       strings.TrimSpace(os.Getenv("HOST_AGENT_TLS_CERT_FILE")),
		ServerKeyFile:        strings.TrimSpace(os.Getenv("HOST_AGENT_TLS_KEY_FILE")),
		ClientCAFile:         strings.TrimSpace(os.Getenv("HOST_AGENT_CLIENT_CA_FILE")),
		AllowedClientDNS:     csvEnv("HOST_AGENT_ALLOWED_CLIENT_DNS"),
		StateDir:             stringEnv("HOST_AGENT_STATE_DIR", "/var/lib/mycloud-host-agent"),
		ImageDir:             stringEnv("LIBVIRT_IMAGE_DIR", "/var/lib/mycloud/images"),
		VolumeDir:            stringEnv("LIBVIRT_VOLUME_DIR", "/var/lib/libvirt/images/mycloud"),
		NetworkName:          stringEnv("LIBVIRT_NETWORK", "default"),
		LibvirtURI:           stringEnv("LIBVIRT_URI", "qemu:///system"),
		VirshPath:            stringEnv("LIBVIRT_VIRSH_PATH", "/usr/bin/virsh"),
		QEMUImgPath:          stringEnv("LIBVIRT_QEMU_IMG_PATH", "/usr/bin/qemu-img"),
		EmulatorPath:         stringEnv("LIBVIRT_EMULATOR_PATH", "/usr/bin/qemu-system-x86_64"),
		OperationTimeout:     5 * time.Minute,
		ImageTransferTimeout: 45 * time.Minute,
		MaxConcurrency:       4,
		ControlPlaneURL:      strings.TrimSpace(os.Getenv("HOST_AGENT_CONTROL_PLANE_URL")),
		HostID:               strings.TrimSpace(os.Getenv("HOST_AGENT_ID")),
		EnrollmentToken:      strings.TrimSpace(os.Getenv("HOST_AGENT_ENROLLMENT_TOKEN")),
		ControlPlaneCAFile:   strings.TrimSpace(os.Getenv("HOST_AGENT_CONTROL_PLANE_CA_FILE")),
		HeartbeatInterval:    30 * time.Second,
	}
	if raw := strings.TrimSpace(os.Getenv("HOST_AGENT_OPERATION_TIMEOUT")); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("parse HOST_AGENT_OPERATION_TIMEOUT: %w", err)
		}
		cfg.OperationTimeout = v
	}
	if raw := strings.TrimSpace(os.Getenv("HOST_AGENT_IMAGE_TRANSFER_TIMEOUT")); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("parse HOST_AGENT_IMAGE_TRANSFER_TIMEOUT: %w", err)
		}
		cfg.ImageTransferTimeout = v
	}
	if raw := strings.TrimSpace(os.Getenv("HOST_AGENT_MAX_CONCURRENCY")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil {
			return Config{}, fmt.Errorf("parse HOST_AGENT_MAX_CONCURRENCY: %w", err)
		}
		cfg.MaxConcurrency = v
	}
	if raw := strings.TrimSpace(os.Getenv("HOST_AGENT_HEARTBEAT_INTERVAL")); raw != "" {
		v, err := time.ParseDuration(raw)
		if err != nil {
			return Config{}, fmt.Errorf("parse HOST_AGENT_HEARTBEAT_INTERVAL: %w", err)
		}
		cfg.HeartbeatInterval = v
	}
	if raw := strings.TrimSpace(os.Getenv("HOST_AGENT_RESERVED_VCPUS")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil {
			return Config{}, fmt.Errorf("parse HOST_AGENT_RESERVED_VCPUS: %w", err)
		}
		cfg.ReservedVCPUs = v
	}
	if raw := strings.TrimSpace(os.Getenv("HOST_AGENT_RESERVED_MEMORY_MIB")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("parse HOST_AGENT_RESERVED_MEMORY_MIB: %w", err)
		}
		cfg.ReservedMemoryMiB = v
	}
	if raw := strings.TrimSpace(os.Getenv("HOST_AGENT_RESERVED_DISK_GIB")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return Config{}, fmt.Errorf("parse HOST_AGENT_RESERVED_DISK_GIB: %w", err)
		}
		cfg.ReservedDiskGiB = v
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.ListenAddr) == "" || strings.TrimSpace(c.Region) == "" {
		return fmt.Errorf("HOST_AGENT_LISTEN_ADDR and HOST_AGENT_REGION are required")
	}
	if c.ServerCertFile == "" || c.ServerKeyFile == "" || c.ClientCAFile == "" || len(c.AllowedClientDNS) == 0 {
		return fmt.Errorf("host agent TLS certificate, key, client CA, and allowed client DNS SANs are required")
	}
	for _, path := range []string{c.StateDir, c.ImageDir, c.VolumeDir} {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("host agent state, image, and volume directories must be absolute paths")
		}
	}
	if !safeNetworkName.MatchString(c.NetworkName) {
		return fmt.Errorf("LIBVIRT_NETWORK contains invalid characters")
	}
	if c.LibvirtURI != "qemu:///system" {
		return fmt.Errorf("LIBVIRT_URI must be qemu:///system")
	}
	for name, path := range map[string]string{"LIBVIRT_VIRSH_PATH": c.VirshPath, "LIBVIRT_QEMU_IMG_PATH": c.QEMUImgPath, "LIBVIRT_EMULATOR_PATH": c.EmulatorPath} {
		if !filepath.IsAbs(path) {
			return fmt.Errorf("%s must be an absolute path", name)
		}
	}
	if c.OperationTimeout < 10*time.Second || c.OperationTimeout > 30*time.Minute {
		return fmt.Errorf("HOST_AGENT_OPERATION_TIMEOUT must be between 10s and 30m")
	}
	if c.ImageTransferTimeout != 0 && (c.ImageTransferTimeout < time.Minute || c.ImageTransferTimeout > 4*time.Hour) {
		return fmt.Errorf("HOST_AGENT_IMAGE_TRANSFER_TIMEOUT must be between 1m and 4h")
	}
	if c.MaxConcurrency < 1 || c.MaxConcurrency > 32 {
		return fmt.Errorf("HOST_AGENT_MAX_CONCURRENCY must be between 1 and 32")
	}
	configuredReporter := c.ControlPlaneURL != "" || c.HostID != "" || c.EnrollmentToken != ""
	if configuredReporter {
		if c.ControlPlaneURL == "" || !hostUUIDPattern.MatchString(c.HostID) || len(c.EnrollmentToken) < 40 || len(c.EnrollmentToken) > 64 {
			return fmt.Errorf("HOST_AGENT_CONTROL_PLANE_URL, HOST_AGENT_ID and HOST_AGENT_ENROLLMENT_TOKEN must be configured together")
		}
		u, err := url.Parse(c.ControlPlaneURL)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
			return fmt.Errorf("HOST_AGENT_CONTROL_PLANE_URL must be an HTTPS origin")
		}
		if c.ControlPlaneCAFile != "" && !filepath.IsAbs(c.ControlPlaneCAFile) {
			return fmt.Errorf("HOST_AGENT_CONTROL_PLANE_CA_FILE must be an absolute path")
		}
		if c.HeartbeatInterval < 10*time.Second || c.HeartbeatInterval > 5*time.Minute {
			return fmt.Errorf("HOST_AGENT_HEARTBEAT_INTERVAL must be between 10s and 5m")
		}
	}
	if c.ReservedVCPUs < 0 || c.ReservedVCPUs >= 4096 || c.ReservedMemoryMiB < 0 || c.ReservedDiskGiB < 0 {
		return fmt.Errorf("host reserved capacity values cannot be negative or exceed supported limits")
	}
	return nil
}

func (c Config) imageTransferTimeout() time.Duration {
	if c.ImageTransferTimeout <= 0 {
		return 45 * time.Minute
	}
	return c.ImageTransferTimeout
}

func (c Config) ServerTLSConfig() (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(c.ServerCertFile, c.ServerKeyFile)
	if err != nil {
		return nil, fmt.Errorf("load host agent server certificate: %w", err)
	}
	caPEM, err := os.ReadFile(c.ClientCAFile)
	if err != nil {
		return nil, fmt.Errorf("read host agent client CA: %w", err)
	}
	clientCAs := x509.NewCertPool()
	if !clientCAs.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("HOST_AGENT_CLIENT_CA_FILE contains no valid certificates")
	}
	allowed := make(map[string]struct{}, len(c.AllowedClientDNS))
	for _, value := range c.AllowedClientDNS {
		value = strings.TrimSpace(value)
		if value == "" || strings.ContainsAny(value, " /\\") {
			return nil, fmt.Errorf("HOST_AGENT_ALLOWED_CLIENT_DNS contains an invalid DNS name")
		}
		allowed[value] = struct{}{}
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    clientCAs,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 {
				return fmt.Errorf("client certificate is required")
			}
			for _, name := range state.PeerCertificates[0].DNSNames {
				if _, ok := allowed[name]; ok {
					return nil
				}
			}
			return fmt.Errorf("client certificate DNS SAN is not allowed")
		},
	}, nil
}

func stringEnv(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func csvEnv(key string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		value := strings.TrimSpace(part)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}
