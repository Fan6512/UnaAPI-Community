package captcha

import (
	"context"
	"errors"
)

var ErrVerificationFailed = errors.New("captcha verification failed")

type Provider interface {
	Verify(ctx context.Context, token, remoteIP, action, idempotencyKey string) error
}

type DisabledProvider struct{}

func (DisabledProvider) Verify(_ context.Context, token, _, _, _ string) error {
	if token == "" {
		return ErrVerificationFailed
	}
	return nil
}
