package hostagent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/compute"
)

type Reporter struct {
	cfg     Config
	client  *http.Client
	logger  *slog.Logger
	collect func() (compute.Capacity, error)
}

func NewReporter(cfg Config, logger *slog.Logger) (*Reporter, error) {
	if cfg.ControlPlaneURL == "" && cfg.HostID == "" && cfg.EnrollmentToken == "" {
		return nil, nil
	}
	if cfg.ControlPlaneURL == "" || cfg.HostID == "" || cfg.EnrollmentToken == "" {
		return nil, fmt.Errorf("control plane URL, host ID, and enrollment token must all be configured")
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = 30 * time.Second
	}
	if logger == nil {
		logger = slog.Default()
	}
	transport := &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, MaxIdleConns: 2, MaxIdleConnsPerHost: 1, IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: 5 * time.Second}
	if cfg.ControlPlaneCAFile != "" {
		pem, err := os.ReadFile(cfg.ControlPlaneCAFile)
		if err != nil {
			return nil, fmt.Errorf("read control-plane CA: %w", err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("control-plane CA file has no valid certificates")
		}
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	}
	return &Reporter{cfg: cfg, client: &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, logger: logger, collect: func() (compute.Capacity, error) { return CollectCapacity(cfg) }}, nil
}

func CollectCapacity(cfg Config) (compute.Capacity, error) {
	if cfg.ReservedVCPUs < 0 || cfg.ReservedMemoryMiB < 0 || cfg.ReservedDiskGiB < 0 {
		return compute.Capacity{}, fmt.Errorf("reserved host capacity values cannot be negative")
	}
	memTotal, memAvailable, err := readMemoryMiB("/proc/meminfo")
	if err != nil {
		return compute.Capacity{}, err
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(cfg.VolumeDir, &fs); err != nil {
		return compute.Capacity{}, fmt.Errorf("read host volume filesystem capacity: %w", err)
	}
	blockSize := uint64(fs.Bsize)
	totalDisk := (fs.Blocks * blockSize) / (1 << 30)
	availableDisk := (fs.Bavail * blockSize) / (1 << 30)
	totalCPU := runtime.NumCPU()
	availableCPU := totalCPU - cfg.ReservedVCPUs
	if availableCPU < 0 {
		availableCPU = 0
	}
	if memAvailable > cfg.ReservedMemoryMiB {
		memAvailable -= cfg.ReservedMemoryMiB
	} else {
		memAvailable = 0
	}
	if availableDisk > uint64(cfg.ReservedDiskGiB) {
		availableDisk -= uint64(cfg.ReservedDiskGiB)
	} else {
		availableDisk = 0
	}
	capacity := compute.Capacity{TotalVCPUs: totalCPU, AvailableVCPUs: availableCPU, TotalMemoryMiB: memTotal, AvailableMemoryMiB: memAvailable, TotalDiskGiB: int64(totalDisk), AvailableDiskGiB: int64(availableDisk), ReportedAt: time.Now().UTC()}
	if err := compute.ValidateCapacity(capacity); err != nil {
		return compute.Capacity{}, fmt.Errorf("host capacity is outside supported limits: %w", err)
	}
	return capacity, nil
}

func readMemoryMiB(path string) (total, available int64, err error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	var hasTotal, hasAvailable bool
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		switch strings.TrimSuffix(fields[0], ":") {
		case "MemTotal":
			total, err = parseMemInfoKiB(fields[1])
			if err != nil {
				return 0, 0, err
			}
			hasTotal = true
		case "MemAvailable":
			available, err = parseMemInfoKiB(fields[1])
			if err != nil {
				return 0, 0, err
			}
			hasAvailable = true
		}
	}
	if err := scanner.Err(); err != nil {
		return 0, 0, err
	}
	if !hasTotal || !hasAvailable || total < 256 || available < 0 || available > total {
		return 0, 0, fmt.Errorf("/proc/meminfo does not contain valid MemTotal and MemAvailable values")
	}
	return total, available, nil
}

func parseMemInfoKiB(value string) (int64, error) {
	var kib int64
	if _, err := fmt.Sscan(value, &kib); err != nil || kib < 0 {
		return 0, fmt.Errorf("invalid /proc/meminfo quantity")
	}
	return kib / 1024, nil
}

func (r *Reporter) Run(ctx context.Context) {
	if r == nil {
		return
	}
	if err := r.send(ctx); err != nil {
		r.logger.WarnContext(ctx, "host_agent_initial_heartbeat_failed", slog.Any("error", err))
	}
	interval := r.cfg.HeartbeatInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := r.send(ctx); err != nil {
				r.logger.WarnContext(ctx, "host_agent_heartbeat_failed", slog.Any("error", err))
			} else {
				r.logger.DebugContext(ctx, "host_agent_heartbeat_sent", slog.String("host_id", r.cfg.HostID))
			}
		}
	}
}

func (r *Reporter) send(ctx context.Context) error {
	capacity, err := r.collect()
	if err != nil {
		return err
	}
	body, err := json.Marshal(capacity)
	if err != nil {
		return err
	}
	base, err := url.Parse(r.cfg.ControlPlaneURL)
	if err != nil {
		return err
	}
	base.Path = "/api/v1/internal/compute/hosts/" + url.PathEscape(r.cfg.HostID) + "/heartbeat"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.cfg.EnrollmentToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := r.client.Do(req)
	if err != nil {
		return fmt.Errorf("send host heartbeat: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("control plane rejected host heartbeat with HTTP %d", resp.StatusCode)
	}
	return nil
}
