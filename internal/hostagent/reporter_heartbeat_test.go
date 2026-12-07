package hostagent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCollectCapacityRejectsNegativeReservations(t *testing.T) {
	cfg := Config{VolumeDir: t.TempDir(), ReservedDiskGiB: -1}
	if _, err := CollectCapacity(cfg); err == nil {
		t.Fatal("negative disk reservation must be rejected")
	}
	cfg.ReservedDiskGiB = 0
	cfg.ReservedMemoryMiB = -1
	if _, err := CollectCapacity(cfg); err == nil {
		t.Fatal("negative memory reservation must be rejected")
	}
}

func TestNewReporterValidationAndDefaultInterval(t *testing.T) {
	if _, err := NewReporter(Config{ControlPlaneURL: "https://cp.internal"}, nil); err == nil {
		t.Fatal("partial reporter configuration must be rejected")
	}
	r, err := NewReporter(Config{
		ControlPlaneURL: "https://cp.internal",
		HostID:          "44444444-4444-4444-8444-444444444444",
		EnrollmentToken: "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789",
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error creating reporter: %v", err)
	}
	if r.cfg.HeartbeatInterval <= 0 {
		t.Fatalf("expected positive default heartbeat interval, got %v", r.cfg.HeartbeatInterval)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r.Run(ctx)
}

func TestReadMemoryMiBRequiresMemAvailable(t *testing.T) {
	meminfo := filepath.Join(t.TempDir(), "meminfo")
	if err := os.WriteFile(meminfo, []byte("MemTotal:       16384000 kB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readMemoryMiB(meminfo); err == nil {
		t.Fatal("expected error when MemAvailable is missing")
	}
	if err := os.WriteFile(meminfo, []byte("MemTotal:       16384000 kB\nMemAvailable:    8192000 kB\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	total, avail, err := readMemoryMiB(meminfo)
	if err != nil {
		t.Fatalf("unexpected error reading valid meminfo: %v", err)
	}
	if total != 16000 || avail != 8000 {
		t.Fatalf("unexpected meminfo values: total=%d avail=%d", total, avail)
	}
}

func TestConfigValidateRejectsNegativeReservationsWithoutReporter(t *testing.T) {
	cfg := Config{
		ListenAddr:       ":9443",
		Region:           "local-1",
		ServerCertFile:   "/etc/mycloud/server.crt",
		ServerKeyFile:    "/etc/mycloud/server.key",
		ClientCAFile:     "/etc/mycloud/ca.crt",
		AllowedClientDNS: []string{"worker.internal"},
		StateDir:         "/var/lib/mycloud-host-agent",
		ImageDir:         "/var/lib/mycloud/images",
		VolumeDir:        "/var/lib/libvirt/images/mycloud",
		NetworkName:      "default",
		LibvirtURI:       "qemu:///system",
		VirshPath:        "/usr/bin/virsh",
		QEMUImgPath:      "/usr/bin/qemu-img",
		EmulatorPath:     "/usr/bin/qemu-system-x86_64",
		OperationTimeout: time.Minute,
		MaxConcurrency:   2,
		ReservedVCPUs:    -1,
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected negative ReservedVCPUs to be rejected even without reporter configured")
	}
}
