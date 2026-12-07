package provisioning

import (
	"errors"
	"testing"
	"time"
)

func TestConfigValidation(t *testing.T) {
	cfg := Config{WorkerID: "worker-1", PollInterval: 5 * time.Second, LeaseDuration: time.Minute, RetryBase: time.Second, RetryMaximum: time.Minute, BatchSize: 10}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	cfg.BatchSize = 101
	if !errors.Is(cfg.Validate(), ErrInvalidInput) {
		t.Fatal("expected invalid batch size")
	}
}
func TestRetryDelayCapsExponentialBackoff(t *testing.T) {
	got := RetryDelay(5*time.Second, 30*time.Second, 8)
	if got != 30*time.Second {
		t.Fatalf("got %s", got)
	}
}
func TestPermanentError(t *testing.T) {
	err := PermanentError{Err: errors.New("bad request")}
	if !IsPermanent(err) {
		t.Fatal("expected permanent error")
	}
	if IsPermanent(errors.New("temporary")) {
		t.Fatal("temporary error classified as permanent")
	}
}
