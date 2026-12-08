package hostagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/provisioning/contract"
)

type fakeExecutor struct {
	provisionCalls int
	deleteCalls    int
}

func (f *fakeExecutor) Provision(_ context.Context, job contract.Job) (contract.Result, error) {
	f.provisionCalls++
	return contract.Result{ExternalResourceID: "libvirt://" + domainName(job.ResourceID)}, nil
}
func (f *fakeExecutor) Delete(_ context.Context, _ contract.Job) error {
	f.deleteCalls++
	return nil
}

func testConfig(dir string) Config {
	return Config{
		ListenAddr: ":9443", Region: "local-1", ServerCertFile: "/tmp/server.crt", ServerKeyFile: "/tmp/server.key",
		ClientCAFile: "/tmp/ca.crt", AllowedClientDNS: []string{"mycloud-provisioner.local"},
		StateDir: filepath.Join(dir, "state"), ImageDir: filepath.Join(dir, "images"), VolumeDir: filepath.Join(dir, "volumes"),
		NetworkName: "default", LibvirtURI: "qemu:///system", VirshPath: "/usr/bin/virsh", QEMUImgPath: "/usr/bin/qemu-img", EmulatorPath: "/usr/bin/qemu-system-x86_64",
		OperationTimeout: time.Minute, MaxConcurrency: 2,
	}
}

func testJob() contract.Job {
	const jobID = "11111111-1111-4111-8111-111111111111"
	const orgID = "22222222-2222-4222-8222-222222222222"
	const projectID = "33333333-3333-4333-8333-333333333333"
	const resourceID = "44444444-4444-4444-8444-444444444444"
	return contract.Job{
		ID: jobID, OrganizationID: orgID, ProjectID: projectID, ResourceID: resourceID,
		Operation: "provision", AttemptCount: 1, IdempotencyKey: jobID,
		Payload: contract.ResourcePayload{
			ResourceID: resourceID, ResourceType: "compute.instance", ResourceKey: "compute.instances",
			Name: "vm-test", Provider: "libvirt", Region: "local-1", Quantity: 1,
			Metadata:       json.RawMessage(`{"compute":{"vcpus":2,"memory_mib":2048,"disk_gib":12,"image":"ubuntu-24.04.qcow2","network":"default"}}`),
			OrganizationID: orgID, ProjectID: projectID,
		},
	}
}

func TestValidateComputeJob(t *testing.T) {
	job := testJob()
	if _, err := ValidateComputeJob(job, "provision"); err != nil {
		t.Fatalf("valid compute job rejected: %v", err)
	}
	job.Payload.Metadata = json.RawMessage(`{"compute":{"vcpus":2,"memory_mib":2048,"disk_gib":12,"image":"../../etc/passwd.qcow2"}}`)
	if _, err := ValidateComputeJob(job, "provision"); !contract.IsPermanent(err) {
		t.Fatalf("path traversal image must be permanent validation error, got %v", err)
	}
	job = testJob()
	job.Payload.ResourceType = "storage.volume"
	if _, err := ValidateComputeJob(job, "provision"); !contract.IsPermanent(err) {
		t.Fatalf("unsupported resource type should be rejected, got %v", err)
	}
	job = testJob()
	job.Payload.Quantity = 2
	if _, err := ValidateComputeJob(job, "provision"); !contract.IsPermanent(err) {
		t.Fatalf("quantity greater than one must be rejected until multi-instance orchestration exists, got %v", err)
	}
}

func TestJournalCachesSuccessfulOperation(t *testing.T) {
	journal, err := NewJournal(filepath.Join(t.TempDir(), "journal"))
	if err != nil {
		t.Fatal(err)
	}
	job := testJob()
	calls := 0
	execute := func(context.Context) (contract.Result, error) {
		calls++
		return contract.Result{ExternalResourceID: "libvirt://mc-44444444444444448444444444444444"}, nil
	}
	first, err := journal.Execute(context.Background(), job, execute)
	if err != nil {
		t.Fatal(err)
	}
	second, err := journal.Execute(context.Background(), job, execute)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || first.ExternalResourceID != second.ExternalResourceID {
		t.Fatalf("expected cached success, calls=%d first=%+v second=%+v", calls, first, second)
	}
	job.Operation = "delete"
	if _, err := journal.Execute(context.Background(), job, execute); !contract.IsPermanent(err) {
		t.Fatalf("reused job id with different operation should be rejected, got %v", err)
	}
	job = testJob()
	job.Payload.Name = "different-payload"
	if _, err := journal.Execute(context.Background(), job, execute); !contract.IsPermanent(err) {
		t.Fatalf("reused job id with a changed payload should be rejected, got %v", err)
	}
}

func TestJournalSerializesConcurrentDuplicateJobsAndReleasesLocks(t *testing.T) {
	journal, err := NewJournal(filepath.Join(t.TempDir(), "journal"))
	if err != nil {
		t.Fatal(err)
	}
	job := testJob()
	const workers = 16
	var wg sync.WaitGroup
	var callsMu sync.Mutex
	calls := 0
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := journal.Execute(context.Background(), job, func(context.Context) (contract.Result, error) {
				callsMu.Lock()
				calls++
				callsMu.Unlock()
				time.Sleep(5 * time.Millisecond)
				return contract.Result{ExternalResourceID: "libvirt://mc-44444444444444448444444444444444"}, nil
			})
			if err != nil {
				errCh <- err
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Errorf("concurrent journal execution failed: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected one underlying operation, got %d", calls)
	}
	journal.locksMu.Lock()
	remainingLocks := len(journal.locks)
	journal.locksMu.Unlock()
	if remainingLocks != 0 {
		t.Fatalf("expected job locks to be released, found %d retained locks", remainingLocks)
	}
}

func TestHTTPHandlerProvisionIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig(dir)
	journal, err := NewJournal(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	executor := &fakeExecutor{}
	handler, err := NewHTTPHandler(cfg, executor, journal, nil)
	if err != nil {
		t.Fatal(err)
	}
	job := testJob()
	body, _ := json.Marshal(job)
	call := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/provision", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", job.ID)
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		return recorder
	}
	first := call()
	second := call()
	if first.Code != http.StatusOK || second.Code != http.StatusOK {
		t.Fatalf("expected 200 responses, got %d and %d: %s / %s", first.Code, second.Code, first.Body, second.Body)
	}
	if executor.provisionCalls != 1 {
		t.Fatalf("expected one provider call after duplicate request, got %d", executor.provisionCalls)
	}
}

func TestHTTPHandlerRejectsWrongRegionAndIdempotencyHeader(t *testing.T) {
	dir := t.TempDir()
	cfg := testConfig(dir)
	journal, _ := NewJournal(cfg.StateDir)
	handler, err := NewHTTPHandler(cfg, &fakeExecutor{}, journal, nil)
	if err != nil {
		t.Fatal(err)
	}
	job := testJob()
	job.Payload.Region = "other-region"
	body, _ := json.Marshal(job)
	req := httptest.NewRequest(http.MethodPost, "/v1/provision", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", job.ID)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected region rejection, got %d", recorder.Code)
	}
	job = testJob()
	body, _ = json.Marshal(job)
	req = httptest.NewRequest(http.MethodPost, "/v1/provision", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "different-key")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("expected idempotency header rejection, got %d", recorder.Code)
	}
}

func TestBuildDomainXMLUsesEscapedAndValidatedFields(t *testing.T) {
	spec := ComputeSpec{VCPUs: 2, MemoryMiB: 2048, DiskGiB: 20, Image: "ubuntu.qcow2"}
	document, err := buildDomainXML("mc-test", filepath.Join(t.TempDir(), "disk.qcow2"), "default", spec, "/usr/bin/qemu-system-x86_64")
	if err != nil {
		t.Fatal(err)
	}
	text := string(document)
	for _, expected := range []string{"<domain type=\"kvm\">", "<vcpu placement=\"static\">2</vcpu>", "<memory unit=\"MiB\">2048</memory>"} {
		if !strings.Contains(text, expected) {
			t.Fatalf("domain XML missing %q: %s", expected, text)
		}
	}
	if strings.Contains(text, "<graphics") {
		t.Fatalf("headless domain XML must not contain a graphics element: %s", text)
	}
	if _, err := buildDomainXML("mc-test", "/tmp/disk.qcow2", "default;destroy", spec, "/usr/bin/qemu-system-x86_64"); err == nil {
		t.Fatal("network name injection must be rejected")
	}
}

func TestResolveBaseImageRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	images := filepath.Join(root, "images")
	volumes := filepath.Join(root, "volumes")
	state := filepath.Join(root, "state")
	for _, dir := range []string{images, volumes, state} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(root, "outside.qcow2")
	if err := os.WriteFile(outside, []byte("base"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(images, "escape.qcow2")); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(root)
	cfg.ImageDir, cfg.VolumeDir, cfg.StateDir = images, volumes, state
	driver, err := NewLibvirtDriver(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := driver.resolveBaseImage("escape.qcow2"); err == nil {
		t.Fatal("symlink that resolves outside image directory must be rejected")
	}
}

type fakeLibvirtRunner struct {
	mu      sync.Mutex
	domain  string
	defined bool
	state   string
}

func (f *fakeLibvirtRunner) Run(_ context.Context, binary string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasSuffix(binary, "qemu-img") {
		if len(args) != 9 || args[0] != "create" {
			return nil, os.ErrInvalid
		}
		return nil, os.WriteFile(args[7], []byte("fake-qcow2"), 0600)
	}
	if len(args) < 3 || args[0] != "-c" || args[1] != "qemu:///system" {
		return nil, os.ErrInvalid
	}
	command := args[2:]
	switch command[0] {
	case "net-info":
		return []byte("Name: default\nActive: yes\n"), nil
	case "list":
		if f.defined {
			return []byte(f.domain + "\n"), nil
		}
		return nil, nil
	case "domstate":
		return []byte(f.state + "\n"), nil
	case "define":
		f.defined, f.state = true, "shut off"
		return []byte("Domain defined"), nil
	case "start":
		f.state = "running"
		return []byte("Domain started"), nil
	case "destroy":
		f.state = "shut off"
		return []byte("Domain destroyed"), nil
	case "undefine":
		f.defined = false
		return []byte("Domain undefined"), nil
	default:
		return nil, os.ErrInvalid
	}
}

func TestLibvirtDriverProvisionAndDelete(t *testing.T) {
	root := t.TempDir()
	images, volumes, state := filepath.Join(root, "images"), filepath.Join(root, "volumes"), filepath.Join(root, "state")
	for _, dir := range []string{images, volumes, state} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(images, "ubuntu-24.04.qcow2"), []byte("base-image"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(root)
	cfg.ImageDir, cfg.VolumeDir, cfg.StateDir = images, volumes, state
	runner := &fakeLibvirtRunner{domain: domainName("44444444-4444-4444-8444-444444444444")}
	driver, err := NewLibvirtDriver(cfg, runner)
	if err != nil {
		t.Fatal(err)
	}
	job := testJob()
	result, err := driver.Provision(context.Background(), job)
	if err != nil {
		t.Fatal(err)
	}
	if result.ExternalResourceID != "libvirt://"+runner.domain {
		t.Fatalf("unexpected external ID %q", result.ExternalResourceID)
	}
	volumePath := driver.volumePath(job.ResourceID)
	if _, err := os.Stat(volumePath); err != nil {
		t.Fatalf("expected managed volume: %v", err)
	}
	deleteJob := job
	deleteJob.ID = "55555555-5555-4555-8555-555555555555"
	deleteJob.IdempotencyKey = deleteJob.ID
	deleteJob.Operation = "delete"
	deleteJob.Payload.ExternalResourceID = result.ExternalResourceID
	if err := driver.Delete(context.Background(), deleteJob); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(volumePath); !os.IsNotExist(err) {
		t.Fatalf("managed volume should be removed, stat err=%v", err)
	}
	if runner.defined {
		t.Fatal("domain should have been undefined")
	}
}

func TestLibvirtDriverRejectsUnconfiguredNetwork(t *testing.T) {
	root := t.TempDir()
	images, volumes, state := filepath.Join(root, "images"), filepath.Join(root, "volumes"), filepath.Join(root, "state")
	for _, dir := range []string{images, volumes, state} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := testConfig(root)
	cfg.ImageDir, cfg.VolumeDir, cfg.StateDir = images, volumes, state
	driver, err := NewLibvirtDriver(cfg, &fakeLibvirtRunner{})
	if err != nil {
		t.Fatal(err)
	}
	job := testJob()
	job.Payload.Metadata = json.RawMessage(`{"compute":{"vcpus":2,"memory_mib":2048,"disk_gib":12,"image":"ubuntu-24.04.qcow2","network":"external"}}`)
	if _, err := driver.Provision(context.Background(), job); !contract.IsPermanent(err) {
		t.Fatalf("network outside configured host network should be permanent error, got %v", err)
	}
}

type failingQEMUImgRunner struct{}

func (failingQEMUImgRunner) Run(_ context.Context, binary string, args ...string) ([]byte, error) {
	if strings.HasSuffix(binary, "qemu-img") {
		if len(args) != 9 {
			return nil, os.ErrInvalid
		}
		if err := os.WriteFile(args[7], []byte("partial-volume"), 0600); err != nil {
			return nil, err
		}
		return nil, errors.New("simulated qemu-img failure")
	}
	return (&fakeLibvirtRunner{}).Run(context.Background(), binary, args...)
}

func TestEnsureVolumeRemovesPartialOutputOnFailure(t *testing.T) {
	root := t.TempDir()
	images, volumes, state := filepath.Join(root, "images"), filepath.Join(root, "volumes"), filepath.Join(root, "state")
	for _, dir := range []string{images, volumes, state} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	imagePath := filepath.Join(images, "ubuntu.qcow2")
	if err := os.WriteFile(imagePath, []byte("base-image"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(root)
	cfg.ImageDir, cfg.VolumeDir, cfg.StateDir = images, volumes, state
	driver, err := NewLibvirtDriver(cfg, failingQEMUImgRunner{})
	if err != nil {
		t.Fatal(err)
	}
	volumePath := driver.volumePath("44444444-4444-4444-8444-444444444444")
	if err := driver.ensureVolume(context.Background(), imagePath, volumePath, 12); err == nil {
		t.Fatal("expected simulated qemu-img failure")
	}
	if _, err := os.Stat(volumePath); !os.IsNotExist(err) {
		t.Fatalf("partial volume must not be published, stat error=%v", err)
	}
	entries, err := filepath.Glob(filepath.Join(volumes, ".mycloud-volume-*.qcow2"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("partial qemu-img output should be removed, found %v", entries)
	}
}

func TestImageTransferTimeoutValidation(t *testing.T) {
	cfg := testConfig(t.TempDir())
	cfg.ImageTransferTimeout = time.Minute - time.Second
	if err := cfg.Validate(); err == nil {
		t.Fatal("image transfer timeout below minimum should be rejected")
	}
	cfg.ImageTransferTimeout = 45 * time.Minute
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid image transfer timeout rejected: %v", err)
	}
}
