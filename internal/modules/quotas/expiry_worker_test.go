package quotas

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

type fakeExpiryStore struct {
	calls     int
	batchSize int
	expired   int
	err       error
	onCall    func()
}

func (f *fakeExpiryStore) ExpireDueReservations(_ context.Context, batchSize int) (int, error) {
	f.calls++
	f.batchSize = batchSize
	if f.onCall != nil {
		f.onCall()
	}
	return f.expired, f.err
}

func TestNewExpiryWorkerValidatesConfiguration(t *testing.T) {
	store := &fakeExpiryStore{}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	if _, err := NewExpiryWorker(store, logger, ExpiryWorkerConfig{
		PollInterval: 0,
		BatchSize:    10,
	}); err == nil {
		t.Fatal("expected invalid poll interval to be rejected")
	}
	if _, err := NewExpiryWorker(store, logger, ExpiryWorkerConfig{
		PollInterval: time.Second,
		BatchSize:    MaxExpiryBatchSize + 1,
	}); err == nil {
		t.Fatal("expected oversized batch to be rejected")
	}
	if _, err := NewExpiryWorker(nil, logger, ExpiryWorkerConfig{
		PollInterval: time.Second,
		BatchSize:    10,
	}); err == nil {
		t.Fatal("expected nil store to be rejected")
	}
}

func TestExpiryWorkerRunOnceUsesBoundedBatch(t *testing.T) {
	store := &fakeExpiryStore{expired: 3}
	worker, err := NewExpiryWorker(store, slog.New(slog.NewTextHandler(io.Discard, nil)), ExpiryWorkerConfig{
		PollInterval: time.Second,
		BatchSize:    10,
	})
	if err != nil {
		t.Fatal(err)
	}

	got, err := worker.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if got != 3 || store.calls != 1 || store.batchSize != 10 {
		t.Fatalf("RunOnce() = %d, calls=%d, batch=%d; want 3, 1, 10", got, store.calls, store.batchSize)
	}
}

func TestExpiryWorkerRunOnceReturnsStoreError(t *testing.T) {
	wantErr := errors.New("database unavailable")
	worker, err := NewExpiryWorker(&fakeExpiryStore{err: wantErr}, nil, ExpiryWorkerConfig{
		PollInterval: time.Second,
		BatchSize:    10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := worker.RunOnce(context.Background()); !errors.Is(err, wantErr) {
		t.Fatalf("RunOnce() error = %v, want %v", err, wantErr)
	}
}

func TestExpiryWorkerRunOnceRejectsInvalidStoreCount(t *testing.T) {
	worker, err := NewExpiryWorker(&fakeExpiryStore{expired: 11}, nil, ExpiryWorkerConfig{
		PollInterval: time.Second,
		BatchSize:    10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := worker.RunOnce(context.Background()); err == nil {
		t.Fatal("expected out-of-range store count to fail")
	}
}

func TestLoadExpiryWorkerConfigDefaultsAndOverrides(t *testing.T) {
	t.Setenv("QUOTA_EXPIRY_POLL_INTERVAL", "")
	t.Setenv("QUOTA_EXPIRY_BATCH_SIZE", "")
	cfg, err := LoadExpiryWorkerConfig()
	if err != nil {
		t.Fatalf("LoadExpiryWorkerConfig() error = %v", err)
	}
	if cfg.PollInterval != DefaultExpiryPollInterval || cfg.BatchSize != DefaultExpiryBatchSize {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	t.Setenv("QUOTA_EXPIRY_POLL_INTERVAL", "30s")
	t.Setenv("QUOTA_EXPIRY_BATCH_SIZE", "75")
	cfg, err = LoadExpiryWorkerConfig()
	if err != nil {
		t.Fatalf("LoadExpiryWorkerConfig() with overrides: %v", err)
	}
	if cfg.PollInterval != 30*time.Second || cfg.BatchSize != 75 {
		t.Fatalf("unexpected overrides: %+v", cfg)
	}
}

func TestLoadExpiryWorkerConfigRejectsInvalidValues(t *testing.T) {
	t.Setenv("QUOTA_EXPIRY_POLL_INTERVAL", "not-a-duration")
	t.Setenv("QUOTA_EXPIRY_BATCH_SIZE", "10")
	if _, err := LoadExpiryWorkerConfig(); err == nil {
		t.Fatal("expected invalid poll interval to fail")
	}

	t.Setenv("QUOTA_EXPIRY_POLL_INTERVAL", "15s")
	t.Setenv("QUOTA_EXPIRY_BATCH_SIZE", "1001")
	if _, err := LoadExpiryWorkerConfig(); err == nil {
		t.Fatal("expected oversized batch size to fail")
	}
}

func TestExpiryWorkerRunsImmediatelyAndStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	store := &fakeExpiryStore{onCall: cancel}
	worker, err := NewExpiryWorker(store, slog.New(slog.NewTextHandler(io.Discard, nil)), ExpiryWorkerConfig{
		PollInterval: time.Hour,
		BatchSize:    10,
	})
	if err != nil {
		t.Fatal(err)
	}

	err = worker.Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", err)
	}
	if store.calls != 1 || store.batchSize != 10 {
		t.Fatalf("initial sweep calls=%d batch=%d; want 1 call with batch 10", store.calls, store.batchSize)
	}
}
