package tenancy

import (
	"errors"
	"time"
)

var (
	ErrInvalidInput            = errors.New("invalid input")
	ErrConflict                = errors.New("resource already exists")
	ErrNotFound                = errors.New("resource not found")
	ErrForbidden               = errors.New("permission denied")
	ErrEmailNotVerified        = errors.New("email address is not verified")
	ErrInvitationEmailMismatch = errors.New("authenticated email does not match invitation")
)

// ErrRateLimited indicates that an actor exceeded an invitation API limit.
var ErrRateLimited = errors.New("rate limit exceeded")

// RateLimitError carries a safe retry duration while preserving errors.Is
// compatibility with ErrRateLimited.
type RateLimitError struct {
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string { return ErrRateLimited.Error() }
func (e *RateLimitError) Unwrap() error { return ErrRateLimited }
