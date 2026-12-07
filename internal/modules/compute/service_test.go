package compute

import (
	"context"
	"crypto/sha256"
	"testing"
)

type fakeRepository struct {
	host         Host
	tokenHash    []byte
	heartbeatErr error
}

func (f *fakeRepository) Register(_ context.Context, _, _ string, _ RegisterHostInput, hash []byte) (Host, error) {
	f.tokenHash = append([]byte(nil), hash...)
	return f.host, nil
}
func (f *fakeRepository) List(context.Context, string, string) ([]Host, error) {
	return []Host{f.host}, nil
}
func (f *fakeRepository) Get(context.Context, string, string, string) (Host, error) {
	return f.host, nil
}
func (f *fakeRepository) SetStatus(context.Context, string, string, string, string) (Host, error) {
	return f.host, nil
}
func (f *fakeRepository) Heartbeat(context.Context, string, []byte, Capacity) error {
	return f.heartbeatErr
}

func TestRegisterReturnsOneTimeTokenAndStoresOnlyHash(t *testing.T) {
	repo := &fakeRepository{host: Host{ID: "44444444-4444-4444-8444-444444444444", Status: HostPending}}
	service := NewService(repo)
	registration, err := service.Register(context.Background(), "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222", RegisterHostInput{Name: "host-1", Region: "local-1", AgentURL: "https://host-1.internal:9443", ServerName: "host-1.internal"})
	if err != nil {
		t.Fatal(err)
	}
	if len(registration.EnrollmentToken) < 40 {
		t.Fatalf("enrollment token unexpectedly short: %d", len(registration.EnrollmentToken))
	}
	want := sha256.Sum256([]byte(registration.EnrollmentToken))
	if string(repo.tokenHash) != string(want[:]) {
		t.Fatal("repository did not receive SHA-256 token hash")
	}
	if string(repo.tokenHash) == registration.EnrollmentToken {
		t.Fatal("raw enrollment token must not be stored")
	}
}

func TestHeartbeatValidation(t *testing.T) {
	repo := &fakeRepository{}
	service := NewService(repo)
	capacity := Capacity{TotalVCPUs: 8, AvailableVCPUs: 6, TotalMemoryMiB: 16384, AvailableMemoryMiB: 8192, TotalDiskGiB: 250, AvailableDiskGiB: 200}
	if err := service.Heartbeat(context.Background(), "44444444-4444-4444-8444-444444444444", "short", capacity); err == nil {
		t.Fatal("short token accepted")
	}
	if err := service.Heartbeat(context.Background(), "44444444-4444-4444-8444-444444444444", "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789", capacity); err != nil {
		t.Fatalf("valid token rejected: %v", err)
	}
}
