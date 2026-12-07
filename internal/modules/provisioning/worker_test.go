package provisioning

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/provisioning/contract"
)

type fakeStore struct {
	jobs   []Job
	status string
	err    error
	calls  int
	retry  bool
	delay  time.Duration
}

func (f *fakeStore) Claim(context.Context, string, int, time.Duration) ([]Job, error) {
	return f.jobs, nil
}
func (f *fakeStore) Finish(_ context.Context, _, _ string, _ Result, err error, retry bool, delay time.Duration) (string, error) {
	f.calls++
	f.err = err
	f.retry = retry
	f.delay = delay
	return f.status, nil
}

type failingProvider struct{ err error }

func (p failingProvider) Provision(context.Context, Job) (Result, error) { return Result{}, p.err }
func (p failingProvider) Delete(context.Context, Job) error              { return p.err }
func validJob() Job {
	id := "11111111-1111-4111-8111-111111111111"
	org := "22222222-2222-4222-8222-222222222222"
	project := "33333333-3333-4333-8333-333333333333"
	return Job{ID: id, OrganizationID: org, ProjectID: project, ResourceID: "44444444-4444-4444-8444-444444444444", Operation: "provision", AttemptCount: 1, IdempotencyKey: id, Payload: ResourcePayload{ResourceID: "44444444-4444-4444-8444-444444444444", OrganizationID: org, ProjectID: project, ResourceType: "compute.instance", ResourceKey: "compute.instances", Name: "test", Provider: "mock", Region: "test-1", Quantity: 1}}
}
func TestWorkerCompletesJob(t *testing.T) {
	job := validJob()
	store := &fakeStore{jobs: []Job{job}, status: "succeeded"}
	registry := NewRegistry()
	if err := registry.Register("mock", MockProvider{}); err != nil {
		t.Fatal(err)
	}
	cfg := Config{WorkerID: "worker-1", PollInterval: time.Second, LeaseDuration: time.Minute, RetryBase: time.Second, RetryMaximum: time.Minute, BatchSize: 5}
	w, err := NewWorker(store, registry, slog.New(slog.NewTextHandler(io.Discard, nil)), cfg)
	if err != nil {
		t.Fatal(err)
	}
	n, err := w.ProcessBatch(context.Background())
	if err != nil || n != 1 || store.calls != 1 || store.err != nil {
		t.Fatalf("n=%d calls=%d err=%v finishErr=%v", n, store.calls, err, store.err)
	}
}
func TestWorkerMarksProviderErrorsRetryable(t *testing.T) {
	job := validJob()
	store := &fakeStore{jobs: []Job{job}, status: "retrying"}
	registry := NewRegistry()
	_ = registry.Register("mock", failingProvider{err: errors.New("temporary provider outage")})
	cfg := Config{WorkerID: "worker-1", PollInterval: time.Second, LeaseDuration: time.Minute, RetryBase: time.Second, RetryMaximum: time.Minute, BatchSize: 5}
	w, _ := NewWorker(store, registry, nil, cfg)
	if _, err := w.ProcessBatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !store.retry || store.err == nil {
		t.Fatal("expected retryable failure")
	}
}
func TestWorkerDeadLettersUnsupportedProvider(t *testing.T) {
	job := validJob()
	job.Payload.Provider = "missing"
	store := &fakeStore{jobs: []Job{job}, status: "dead_letter"}
	w, _ := NewWorker(store, NewRegistry(), nil, Config{WorkerID: "worker-1", PollInterval: time.Second, LeaseDuration: time.Minute, RetryBase: time.Second, RetryMaximum: time.Minute, BatchSize: 5})
	if _, err := w.ProcessBatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if store.retry || !IsPermanent(store.err) {
		t.Fatal("unsupported provider must be permanent")
	}
}

func TestWorkerProcessesDeleteOperation(t *testing.T) {
	job := validJob()
	job.Operation = "delete"
	job.Payload.ExternalResourceID = "provider-resource-123"
	store := &fakeStore{jobs: []Job{job}, status: "succeeded"}
	registry := NewRegistry()
	if err := registry.Register("mock", MockProvider{}); err != nil {
		t.Fatal(err)
	}
	cfg := Config{WorkerID: "worker-1", PollInterval: time.Second, LeaseDuration: time.Minute, RetryBase: time.Second, RetryMaximum: time.Minute, BatchSize: 5}
	worker, err := NewWorker(store, registry, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	processed, err := worker.ProcessBatch(context.Background())
	if err != nil || processed != 1 || store.calls != 1 || store.err != nil {
		t.Fatalf("processed=%d calls=%d err=%v finishErr=%v", processed, store.calls, err, store.err)
	}
}

type placementFakeStore struct {
	fakeStore
	placement    *contract.Placement
	placementErr error
	resolveCalls int
}

func (f *placementFakeStore) ResolvePlacement(_ context.Context, _ Job, _ string) (*contract.Placement, error) {
	f.resolveCalls++
	return f.placement, f.placementErr
}

type placementRecorderProvider struct{ seen *contract.Placement }

func (p *placementRecorderProvider) Provision(_ context.Context, job Job) (Result, error) {
	p.seen = job.Placement
	return Result{ExternalResourceID: "libvirt://mc-44444444444444444444444444444444"}, nil
}
func (p *placementRecorderProvider) Delete(context.Context, Job) error { return nil }

func TestWorkerResolvesAndPassesComputePlacement(t *testing.T) {
	job := validJob()
	job.Payload.Provider = "libvirt"
	job.Payload.Region = "local-1"
	placement := &contract.Placement{HostID: "55555555-5555-4555-8555-555555555555", Region: "local-1", AgentURL: "https://host.internal:9443", ServerName: "host.internal"}
	store := &placementFakeStore{fakeStore: fakeStore{jobs: []Job{job}, status: "succeeded"}, placement: placement}
	provider := &placementRecorderProvider{}
	registry := NewRegistry()
	if err := registry.Register("libvirt", provider); err != nil {
		t.Fatal(err)
	}
	worker, err := NewWorker(store, registry, nil, Config{WorkerID: "worker-1", PollInterval: time.Second, LeaseDuration: time.Minute, RetryBase: time.Second, RetryMaximum: time.Minute, BatchSize: 5})
	if err != nil {
		t.Fatal(err)
	}
	processed, err := worker.ProcessBatch(context.Background())
	if err != nil || processed != 1 {
		t.Fatalf("processed=%d err=%v", processed, err)
	}
	if store.resolveCalls != 1 || provider.seen == nil || provider.seen.HostID != placement.HostID {
		t.Fatalf("placement was not passed to provider: store=%d placement=%+v", store.resolveCalls, provider.seen)
	}
}

func TestWorkerRetriesWhenNoComputeCapacity(t *testing.T) {
	job := validJob()
	job.Payload.Provider = "libvirt"
	store := &placementFakeStore{fakeStore: fakeStore{jobs: []Job{job}, status: "retrying"}, placementErr: ErrNoCapacity}
	registry := NewRegistry()
	_ = registry.Register("libvirt", &placementRecorderProvider{})
	worker, _ := NewWorker(store, registry, nil, Config{WorkerID: "worker-1", PollInterval: time.Second, LeaseDuration: time.Minute, RetryBase: time.Second, RetryMaximum: time.Minute, BatchSize: 5})
	if _, err := worker.ProcessBatch(context.Background()); err != nil {
		t.Fatal(err)
	}
	if store.calls != 1 || !store.retry || !errors.Is(store.err, ErrNoCapacity) {
		t.Fatalf("no-capacity error was not scheduled for retry: calls=%d retry=%v err=%v", store.calls, store.retry, store.err)
	}
}
