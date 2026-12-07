// Package provisioning provides durable asynchronous resource provisioning.
package provisioning

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/dev-gopi/mycloud/internal/modules/provisioning/contract"
)

var (
	ErrNotConfigured = errors.New("provisioning component is not configured")
	ErrNoCapacity    = errors.New("no eligible compute host has sufficient capacity")
	ErrInvalidInput  = contract.ErrInvalidInput
	workerIDPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
)

type Job = contract.Job

type ResourcePayload = contract.ResourcePayload

type Result = contract.Result

type PermanentError = contract.PermanentError

func IsPermanent(err error) bool { return contract.IsPermanent(err) }

func ValidateJob(job Job) error { return contract.ValidateJob(job) }

type Provider interface {
	Provision(context.Context, Job) (Result, error)
	Delete(context.Context, Job) error
}

type Store interface {
	Claim(context.Context, string, int, time.Duration) ([]Job, error)
	Finish(context.Context, string, string, Result, error, bool, time.Duration) (string, error)
}

type Config struct {
	WorkerID      string
	PollInterval  time.Duration
	LeaseDuration time.Duration
	RetryBase     time.Duration
	RetryMaximum  time.Duration
	BatchSize     int
}

func (c Config) Validate() error {
	if !workerIDPattern.MatchString(c.WorkerID) || c.PollInterval < time.Second || c.PollInterval > time.Hour ||
		c.LeaseDuration < 10*time.Second || c.LeaseDuration > time.Hour || c.RetryBase < time.Second ||
		c.RetryMaximum < c.RetryBase || c.RetryMaximum > time.Hour || c.BatchSize < 1 || c.BatchSize > 100 {
		return ErrInvalidInput
	}
	return nil
}

func RetryDelay(base, maximum time.Duration, attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	delay := base
	for i := 1; i < attempt && delay < maximum; i++ {
		if delay > maximum/2 {
			return maximum
		}
		delay *= 2
	}
	if delay > maximum {
		return maximum
	}
	return delay
}
