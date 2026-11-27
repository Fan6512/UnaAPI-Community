package newapi

import "errors"

var (
	ErrNotConfigured   = errors.New("new-api adapter is not configured")
	ErrInvalidRequest  = errors.New("new-api request is invalid")
	ErrUnauthorized    = errors.New("new-api authorization failed")
	ErrConflict        = errors.New("new-api idempotency conflict")
	ErrRecoveryExpired = errors.New("new-api idempotency recovery expired")
	ErrNotFound        = errors.New("new-api token was not found")
	ErrRateLimited     = errors.New("new-api request was rate limited")
	ErrUnavailable     = errors.New("new-api is unavailable")
	ErrInvalidResponse = errors.New("new-api returned an invalid response")
)

type RecoveryExpiredError struct {
	ExternalID string
}

func (e *RecoveryExpiredError) Error() string { return ErrRecoveryExpired.Error() }

func (e *RecoveryExpiredError) Unwrap() error { return ErrRecoveryExpired }
