package provisioning

import (
	"context"
	"fmt"
	"strings"
)

type Registry struct{ providers map[string]Provider }

func NewRegistry() *Registry { return &Registry{providers: make(map[string]Provider)} }

func (r *Registry) Len() int {
	if r == nil {
		return 0
	}
	return len(r.providers)
}
func (r *Registry) Register(name string, provider Provider) error {
	if r == nil || provider == nil || strings.TrimSpace(name) == "" || name != strings.TrimSpace(name) {
		return ErrInvalidInput
	}
	if _, exists := r.providers[name]; exists {
		return fmt.Errorf("provider %q is already registered", name)
	}
	r.providers[name] = provider
	return nil
}
func (r *Registry) Resolve(name string) (Provider, error) {
	if r == nil {
		return nil, ErrNotConfigured
	}
	provider, ok := r.providers[name]
	if !ok {
		return nil, PermanentError{Err: fmt.Errorf("provider adapter %q is not registered", name)}
	}
	return provider, nil
}

// MockProvider is intentionally opt-in and must never be enabled in production.
type MockProvider struct{}

func (MockProvider) Provision(_ context.Context, job Job) (Result, error) {
	if err := ValidateJob(job); err != nil {
		return Result{}, PermanentError{Err: err}
	}
	return Result{ExternalResourceID: "mock://" + job.Payload.Provider + "/" + job.ID}, nil
}

func (MockProvider) Delete(_ context.Context, _ Job) error { return nil }
