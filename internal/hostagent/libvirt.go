package hostagent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/dev-gopi/mycloud/internal/modules/provisioning/contract"
)

type CommandRunner interface {
	Run(context.Context, string, ...string) ([]byte, error)
}

type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, binary string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err != nil {
		message := strings.TrimSpace(stderr.String())
		if message != "" {
			return stdout, fmt.Errorf("%s: %w", message, err)
		}
		return stdout, err
	}
	return stdout, nil
}

type LibvirtDriver struct {
	imageDir    string
	volumeDir   string
	networkName string
	libvirtURI  string
	virshPath   string
	qemuImgPath string
	emulator    string
	runner      CommandRunner
}

func NewLibvirtDriver(cfg Config, runner CommandRunner) (*LibvirtDriver, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if runner == nil {
		runner = ExecRunner{}
	}
	if err := os.MkdirAll(cfg.VolumeDir, 0750); err != nil {
		return nil, fmt.Errorf("create libvirt volume directory: %w", err)
	}
	return &LibvirtDriver{
		imageDir: cfg.ImageDir, volumeDir: cfg.VolumeDir, networkName: cfg.NetworkName, libvirtURI: cfg.LibvirtURI,
		virshPath: cfg.VirshPath, qemuImgPath: cfg.QEMUImgPath, emulator: cfg.EmulatorPath, runner: runner,
	}, nil
}

func (d *LibvirtDriver) Provision(ctx context.Context, job contract.Job) (contract.Result, error) {
	spec, err := ValidateComputeJob(job, "provision")
	if err != nil {
		return contract.Result{}, err
	}
	domain := domainName(job.ResourceID)
	network := spec.Network
	if network == "" {
		network = d.networkName
	}
	if network != d.networkName {
		return contract.Result{}, contract.PermanentError{Err: fmt.Errorf("requested network does not match the host agent configured network")}
	}
	networkInfo, err := d.run(ctx, d.virshPath, "net-info", network)
	if err != nil {
		return contract.Result{}, contract.PermanentError{Err: fmt.Errorf("configured libvirt network %q is unavailable: %w", network, err)}
	}
	if !libvirtNetworkIsActive(networkInfo) {
		return contract.Result{}, contract.PermanentError{Err: fmt.Errorf("configured libvirt network %q is not active", network)}
	}
	exists, err := d.domainExists(ctx, domain)
	if err != nil {
		return contract.Result{}, err
	}
	if exists {
		state, err := d.run(ctx, d.virshPath, "domstate", domain)
		if err != nil {
			return contract.Result{}, fmt.Errorf("inspect existing libvirt domain: %w", err)
		}
		if strings.Contains(strings.ToLower(string(state)), "shut off") {
			if _, err := d.run(ctx, d.virshPath, "start", domain); err != nil {
				return contract.Result{}, fmt.Errorf("start existing libvirt domain: %w", err)
			}
		}
		return contract.Result{ExternalResourceID: "libvirt://" + domain}, nil
	}

	imagePath, err := d.resolveBaseImage(spec.Image)
	if err != nil {
		return contract.Result{}, contract.PermanentError{Err: err}
	}
	volumePath := d.volumePath(job.ResourceID)
	if err := d.ensureVolume(ctx, imagePath, volumePath, spec.DiskGiB); err != nil {
		return contract.Result{}, err
	}
	xmlBytes, err := buildDomainXML(domain, volumePath, network, spec, d.emulator)
	if err != nil {
		return contract.Result{}, contract.PermanentError{Err: err}
	}
	if err := d.defineDomain(ctx, xmlBytes); err != nil {
		return contract.Result{}, err
	}
	if _, err := d.run(ctx, d.virshPath, "start", domain); err != nil {
		return contract.Result{}, fmt.Errorf("start libvirt domain %s: %w", domain, err)
	}
	return contract.Result{ExternalResourceID: "libvirt://" + domain}, nil
}

func (d *LibvirtDriver) Delete(ctx context.Context, job contract.Job) error {
	if _, err := ValidateComputeJob(job, "delete"); err != nil {
		return err
	}
	domain := domainName(job.ResourceID)
	exists, err := d.domainExists(ctx, domain)
	if err != nil {
		return err
	}
	if exists {
		state, err := d.run(ctx, d.virshPath, "domstate", domain)
		if err != nil {
			return fmt.Errorf("inspect libvirt domain before deletion: %w", err)
		}
		stateText := strings.ToLower(string(state))
		if strings.Contains(stateText, "running") || strings.Contains(stateText, "paused") || strings.Contains(stateText, "blocked") {
			if _, err := d.run(ctx, d.virshPath, "destroy", domain); err != nil {
				return fmt.Errorf("stop libvirt domain before deletion: %w", err)
			}
		}
		if _, err := d.run(ctx, d.virshPath, "undefine", domain); err != nil {
			return fmt.Errorf("undefine libvirt domain: %w", err)
		}
	}
	volume := d.volumePath(job.ResourceID)
	info, err := os.Lstat(volume)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect libvirt volume: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return contract.PermanentError{Err: fmt.Errorf("refusing to remove non-regular managed volume")}
	}
	if err := os.Remove(volume); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove libvirt volume: %w", err)
	}
	return nil
}

func libvirtNetworkIsActive(output []byte) bool {
	scanner := bufio.NewScanner(bytes.NewReader(output))

	for scanner.Scan() {
		line := scanner.Text()
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}

		if strings.EqualFold(strings.TrimSpace(key), "Active") {
			return strings.EqualFold(strings.TrimSpace(value), "yes")
		}
	}

	return false
}

func (d *LibvirtDriver) domainExists(ctx context.Context, domain string) (bool, error) {
	output, err := d.run(ctx, d.virshPath, "list", "--all", "--name")
	if err != nil {
		return false, fmt.Errorf("list libvirt domains: %w", err)
	}
	for _, line := range strings.Split(string(output), "\n") {
		if strings.TrimSpace(line) == domain {
			return true, nil
		}
	}
	return false, nil
}

func (d *LibvirtDriver) resolveBaseImage(name string) (string, error) {
	if !imageNamePattern.MatchString(name) || filepath.Base(name) != name || strings.Contains(name, "..") {
		return "", fmt.Errorf("base image name is invalid")
	}
	baseDir, err := filepath.EvalSymlinks(d.imageDir)
	if err != nil {
		return "", fmt.Errorf("resolve configured image directory: %w", err)
	}
	candidate := filepath.Join(baseDir, name)
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", fmt.Errorf("resolve configured base image: %w", err)
	}
	rel, err := filepath.Rel(baseDir, resolved)
	if err != nil || rel == "." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || rel == ".." {
		return "", fmt.Errorf("base image resolves outside configured image directory")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("base image must be a regular file")
	}
	return resolved, nil
}

func (d *LibvirtDriver) volumePath(resourceID string) string {
	return filepath.Join(d.volumeDir, "mycloud-"+strings.ReplaceAll(strings.ToLower(resourceID), "-", "")+".qcow2")
}

func (d *LibvirtDriver) ensureVolume(ctx context.Context, imagePath, volumePath string, diskGiB int64) error {
	info, err := os.Lstat(volumePath)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return contract.PermanentError{Err: fmt.Errorf("managed volume path is not a regular file")}
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect managed volume: %w", err)
	}
	tmp, err := os.CreateTemp(d.volumeDir, ".mycloud-volume-*.qcow2")
	if err != nil {
		return fmt.Errorf("reserve temporary qcow2 path: %w", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temporary qcow2 reservation: %w", err)
	}
	if err := os.Remove(tmpPath); err != nil {
		return fmt.Errorf("prepare temporary qcow2 path: %w", err)
	}
	defer os.Remove(tmpPath)
	if _, err := d.run(ctx, d.qemuImgPath, "create", "-f", "qcow2", "-F", "qcow2", "-b", imagePath, tmpPath, fmt.Sprintf("%dG", diskGiB)); err != nil {
		return fmt.Errorf("create qcow2 volume: %w", err)
	}
	info, err = os.Lstat(tmpPath)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return contract.PermanentError{Err: fmt.Errorf("qemu-img did not create a regular temporary managed volume")}
	}
	// QEMU runs under the configured libvirt group and needs write access to
	// the disk image, but not write access to the containing directory.
	if err := os.Chmod(tmpPath, 0660); err != nil {
		return fmt.Errorf("set managed qcow2 volume permissions: %w", err)
	}
	if err := os.Rename(tmpPath, volumePath); err != nil {
		return fmt.Errorf("publish managed qcow2 volume: %w", err)
	}
	return nil
}

func (d *LibvirtDriver) defineDomain(ctx context.Context, document []byte) error {
	file, err := os.CreateTemp("", "mycloud-domain-*.xml")
	if err != nil {
		return fmt.Errorf("create temporary libvirt domain XML: %w", err)
	}
	path := file.Name()
	defer os.Remove(path)
	if err := file.Chmod(0600); err != nil {
		file.Close()
		return err
	}
	if _, err := file.Write(document); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if _, err := d.run(ctx, d.virshPath, "define", path); err != nil {
		return fmt.Errorf("define libvirt domain: %w", err)
	}
	return nil
}

func (d *LibvirtDriver) run(ctx context.Context, binary string, args ...string) ([]byte, error) {
	if binary == d.virshPath {
		args = append([]string{"-c", d.libvirtURI}, args...)
	}
	output, err := d.runner.Run(ctx, binary, args...)
	if err != nil {
		return output, fmt.Errorf("%s %s: %w", filepath.Base(binary), strings.Join(args, " "), err)
	}
	return output, nil
}

type xmlDomain struct {
	XMLName       xml.Name    `xml:"domain"`
	Type          string      `xml:"type,attr"`
	Name          string      `xml:"name"`
	Memory        xmlMemory   `xml:"memory"`
	CurrentMemory xmlMemory   `xml:"currentMemory"`
	VCPU          xmlVCPU     `xml:"vcpu"`
	OS            xmlOS       `xml:"os"`
	Features      xmlFeatures `xml:"features"`
	CPU           xmlCPU      `xml:"cpu"`
	Clock         xmlClock    `xml:"clock"`
	OnPoweroff    string      `xml:"on_poweroff"`
	OnReboot      string      `xml:"on_reboot"`
	OnCrash       string      `xml:"on_crash"`
	Devices       xmlDevices  `xml:"devices"`
}

type xmlMemory struct {
	Unit  string `xml:"unit,attr"`
	Value int64  `xml:",chardata"`
}
type xmlVCPU struct {
	Placement string `xml:"placement,attr"`
	Value     int    `xml:",chardata"`
}
type xmlOS struct {
	Type xmlOSType `xml:"type"`
	Boot xmlBoot   `xml:"boot"`
}
type xmlOSType struct {
	Arch    string `xml:"arch,attr"`
	Machine string `xml:"machine,attr"`
	Value   string `xml:",chardata"`
}
type xmlBoot struct {
	Dev string `xml:"dev,attr"`
}
type xmlFeatures struct {
	ACPI struct{} `xml:"acpi"`
	APIC struct{} `xml:"apic"`
}
type xmlCPU struct {
	Mode  string `xml:"mode,attr"`
	Check string `xml:"check,attr"`
}
type xmlClock struct {
	Offset string `xml:"offset,attr"`
}
type xmlDevices struct {
	Emulator  string       `xml:"emulator"`
	Disk      xmlDisk      `xml:"disk"`
	Interface xmlInterface `xml:"interface"`
	Console   xmlConsole   `xml:"console"`
}
type xmlDisk struct {
	Type   string    `xml:"type,attr"`
	Device string    `xml:"device,attr"`
	Driver xmlDriver `xml:"driver"`
	Source xmlSource `xml:"source"`
	Target xmlTarget `xml:"target"`
}
type xmlDriver struct {
	Name string `xml:"name,attr"`
	Type string `xml:"type,attr"`
}
type xmlSource struct {
	File string `xml:"file,attr"`
}
type xmlTarget struct {
	Dev string `xml:"dev,attr"`
	Bus string `xml:"bus,attr"`
}
type xmlInterface struct {
	Type   string           `xml:"type,attr"`
	Source xmlNetworkSource `xml:"source"`
	Model  xmlModel         `xml:"model"`
}
type xmlNetworkSource struct {
	Network string `xml:"network,attr"`
}
type xmlModel struct {
	Type string `xml:"type,attr"`
}
type xmlConsole struct {
	Type   string           `xml:"type,attr"`
	Target xmlConsoleTarget `xml:"target"`
}
type xmlConsoleTarget struct {
	Type string `xml:"type,attr"`
	Port string `xml:"port,attr"`
}

func buildDomainXML(name, volume, network string, spec ComputeSpec, emulator string) ([]byte, error) {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(volume) == "" || !safeNetworkName.MatchString(network) || strings.TrimSpace(emulator) == "" {
		return nil, fmt.Errorf("invalid libvirt domain definition")
	}
	var features xmlFeatures
	document := xmlDomain{
		Type: "kvm", Name: name,
		Memory:        xmlMemory{Unit: "MiB", Value: spec.MemoryMiB},
		CurrentMemory: xmlMemory{Unit: "MiB", Value: spec.MemoryMiB},
		VCPU:          xmlVCPU{Placement: "static", Value: spec.VCPUs},
		OS:            xmlOS{Type: xmlOSType{Arch: "x86_64", Machine: "q35", Value: "hvm"}, Boot: xmlBoot{Dev: "hd"}},
		Features:      features, CPU: xmlCPU{Mode: "host-passthrough", Check: "none"}, Clock: xmlClock{Offset: "utc"},
		OnPoweroff: "destroy", OnReboot: "restart", OnCrash: "destroy",
		Devices: xmlDevices{
			Emulator:  emulator,
			Disk:      xmlDisk{Type: "file", Device: "disk", Driver: xmlDriver{Name: "qemu", Type: "qcow2"}, Source: xmlSource{File: volume}, Target: xmlTarget{Dev: "vda", Bus: "virtio"}},
			Interface: xmlInterface{Type: "network", Source: xmlNetworkSource{Network: network}, Model: xmlModel{Type: "virtio"}},
			Console:   xmlConsole{Type: "pty", Target: xmlConsoleTarget{Type: "serial", Port: "0"}},
		},
	}
	return xml.MarshalIndent(document, "", "  ")
}
