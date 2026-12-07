package provisioning

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/provisioning/contract"
)

type PlacementResolver interface {
	ResolvePlacement(context.Context, Job, string) (*contract.Placement, error)
}

type Worker struct {
	store    Store
	registry *Registry
	logger   *slog.Logger
	cfg      Config
}

func NewWorker(store Store, registry *Registry, logger *slog.Logger, cfg Config) (*Worker, error) {
	if store == nil || registry == nil {
		return nil, ErrNotConfigured
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Worker{store: store, registry: registry, logger: logger, cfg: cfg}, nil
}
func (w *Worker) Run(ctx context.Context) error {
	if w == nil || w.store == nil {
		return ErrNotConfigured
	}
	ticker := time.NewTicker(w.cfg.PollInterval)
	defer ticker.Stop()
	for {
		if _, err := w.ProcessBatch(ctx); err != nil && !errors.Is(err, context.Canceled) {
			w.logger.ErrorContext(ctx, "provisioning_batch_failed", slog.Any("error", err))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
func (w *Worker) ProcessBatch(ctx context.Context) (int, error) {
	if w == nil || w.store == nil || w.registry == nil {
		return 0, ErrNotConfigured
	}
	jobs, err := w.store.Claim(ctx, w.cfg.WorkerID, w.cfg.BatchSize, w.cfg.LeaseDuration)
	if err != nil {
		return 0, err
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	processed := 0
	var firstErr error
	for _, job := range jobs {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(job Job) {
			defer wg.Done()
			if err := w.processJob(ctx, job); err != nil {
				mu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				mu.Unlock()
				return
			}
			mu.Lock()
			processed++
			mu.Unlock()
		}(job)
	}
	wg.Wait()
	return processed, firstErr
}

func (w *Worker) processJob(ctx context.Context, job Job) error {
	if err := ValidateJob(job); err != nil {
		if _, finishErr := w.store.Finish(ctx, job.ID, w.cfg.WorkerID, Result{}, err, false, 0); finishErr != nil {
			return fmt.Errorf("dead-letter invalid provisioning job %s: %w", job.ID, finishErr)
		}
		return nil
	}
	var operationErr error
	if job.Payload.Provider == "libvirt" {
		if resolver, ok := w.store.(PlacementResolver); ok {
			job.Placement, operationErr = resolver.ResolvePlacement(ctx, job, w.cfg.WorkerID)
		}
	}
	provider, resolveErr := w.registry.Resolve(job.Payload.Provider)
	if operationErr == nil {
		operationErr = resolveErr
	}
	var result Result
	if operationErr == nil {
		switch job.Operation {
		case "provision":
			result, operationErr = provider.Provision(ctx, job)
		case "delete":
			operationErr = provider.Delete(ctx, job)
			if operationErr == nil {
				result.ExternalResourceID = job.Payload.ExternalResourceID
				if result.ExternalResourceID == "" {
					// The SQL finalizer ignores this field for delete operations;
					// the non-empty sentinel keeps the shared store contract strict.
					result.ExternalResourceID = "no-external-resource"
				}
			}
		default:
			operationErr = PermanentError{Err: fmt.Errorf("unsupported provisioning operation %q", job.Operation)}
		}
	}
	if operationErr == nil && job.Operation == "provision" && strings.TrimSpace(result.ExternalResourceID) == "" {
		operationErr = PermanentError{Err: fmt.Errorf("provider returned an empty external resource id")}
	}
	retryable := operationErr != nil && !IsPermanent(operationErr)
	retryDelay := RetryDelay(w.cfg.RetryBase, w.cfg.RetryMaximum, job.AttemptCount)
	status, finishErr := w.store.Finish(ctx, job.ID, w.cfg.WorkerID, result, operationErr, retryable, retryDelay)
	if finishErr != nil {
		return fmt.Errorf("finalize provisioning job %s: %w", job.ID, finishErr)
	}
	if operationErr != nil {
		w.logger.WarnContext(ctx, "provisioning_job_failed", slog.String("job_id", job.ID), slog.Int("attempt", job.AttemptCount), slog.String("status", status), slog.Any("error", operationErr))
	} else {
		w.logger.InfoContext(ctx, "provisioning_job_completed", slog.String("job_id", job.ID), slog.String("resource_id", job.ResourceID), slog.String("status", status))
	}
	return nil
}
