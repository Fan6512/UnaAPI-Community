package newapi

import "context"

// Adapter is the only boundary through which UnaAPI domain services may call new-api.
// Implementations must not leak new-api DTOs into the domain layer.
type Adapter interface {
	CreateToken(ctx context.Context, command CreateTokenCommand) (Token, error)
	RecoverToken(ctx context.Context, command CreateTokenCommand) (Token, error)
	DisableToken(ctx context.Context, externalID string) error
}

type CreateTokenCommand struct {
	IdempotencyKey string
	UnaUserID      string
	Name           string
	Quota          int64
}

type Token struct {
	ExternalID string
	RawKey     string
}

// DisabledAdapter keeps read-only UnaAPI capabilities available before the Admin API PoC is complete.
// Mutating operations fail explicitly so callers never receive locally generated, unusable credentials.
type DisabledAdapter struct{}

func (DisabledAdapter) CreateToken(context.Context, CreateTokenCommand) (Token, error) {
	return Token{}, ErrNotConfigured
}
func (DisabledAdapter) RecoverToken(context.Context, CreateTokenCommand) (Token, error) {
	return Token{}, ErrNotConfigured
}
func (DisabledAdapter) DisableToken(context.Context, string) error { return ErrNotConfigured }
