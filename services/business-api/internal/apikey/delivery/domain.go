package delivery

import (
	"errors"
	"strings"
	"time"
)

const (
	ContractVersion = "api-key-delivery.v1"
	DefaultPrefix   = "una:api_key_delivery:v1:"
	rawKeyPrefix    = "sk-una-"
	rawKeyBodySize  = 48
)

var (
	ErrInvalidDelivery     = errors.New("invalid API Key delivery")
	ErrInvalidKeyring      = errors.New("invalid API Key delivery keyring")
	ErrInsecureKeyringFile = errors.New("insecure API Key delivery keyring file")
	ErrCorruptDelivery     = errors.New("corrupt API Key delivery")
	ErrDeliveryMismatch    = errors.New("API Key delivery mismatch")
	ErrUnknownKEK          = errors.New("API Key delivery KEK unavailable")
)

type Logger interface {
	Printf(format string, values ...any)
}

type Config struct {
	Logger Logger
	Now    func() time.Time
}

type PutCommand struct {
	APIKeyID    string
	UserID      string
	OperationID string
	RawKey      []byte
	ExpiresAt   time.Time
}

func validIdentifier(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func validRawKey(value []byte) bool {
	if len(value) != len(rawKeyPrefix)+rawKeyBodySize || string(value[:len(rawKeyPrefix)]) != rawKeyPrefix {
		return false
	}
	for _, r := range value[len(rawKeyPrefix):] {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}
