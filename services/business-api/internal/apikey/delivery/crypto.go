package delivery

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/secretbox"
)

const maxEnvelopeSize = 4 * 1024

type Keyring struct{ inner secretbox.Keyring }

func NewKeyring(currentVersion string, keys map[string][]byte) (Keyring, error) {
	inner, err := secretbox.NewKeyring(currentVersion, keys)
	if err != nil {
		return Keyring{}, ErrInvalidKeyring
	}
	return Keyring{inner: inner}, nil
}

func LoadKeyringFile(path string, requirePrivatePermissions bool) (Keyring, error) {
	inner, err := secretbox.LoadKeyringFile(path, requirePrivatePermissions)
	if err != nil {
		if errors.Is(err, secretbox.ErrInsecureKeyringFile) {
			return Keyring{}, ErrInsecureKeyringFile
		}
		return Keyring{}, ErrInvalidKeyring
	}
	return Keyring{inner: inner}, nil
}

func (k Keyring) CurrentVersion() string { return k.inner.CurrentVersion() }

type envelope struct {
	ContractVersion string `json:"contract_version"`
	KEKVersion      string `json:"kek_version"`
	Nonce           []byte `json:"nonce"`
	Ciphertext      []byte `json:"ciphertext"`
	OperationID     string `json:"operation_id"`
	ExpiresAtUnixMS int64  `json:"expires_at_unix_ms"`
}

type aadFields struct {
	ContractVersion string `json:"contract_version"`
	APIKeyID        string `json:"api_key_id"`
	UserID          string `json:"user_id"`
	OperationID     string `json:"operation_id"`
	ExpiresAtUnixMS int64  `json:"expires_at_unix_ms"`
	KEKVersion      string `json:"kek_version"`
}

func (k Keyring) seal(command PutCommand) (envelope, error) {
	value := envelope{ContractVersion: ContractVersion, KEKVersion: k.CurrentVersion(), OperationID: command.OperationID, ExpiresAtUnixMS: command.ExpiresAt.UnixMilli()}
	sealed, err := k.inner.Seal(command.RawKey, makeAAD(command.APIKeyID, command.UserID, value))
	if err != nil {
		if errors.Is(err, secretbox.ErrUnknownKEK) {
			return envelope{}, ErrUnknownKEK
		}
		return envelope{}, ErrCorruptDelivery
	}
	value.KEKVersion, value.Nonce, value.Ciphertext = sealed.KEKVersion, sealed.Nonce, sealed.Ciphertext
	return value, nil
}

func (k Keyring) open(apiKeyID, userID string, value envelope) ([]byte, error) {
	plaintext, err := k.inner.Open(secretbox.Sealed{KEKVersion: value.KEKVersion, Nonce: value.Nonce, Ciphertext: value.Ciphertext}, makeAAD(apiKeyID, userID, value))
	if err != nil {
		if errors.Is(err, secretbox.ErrUnknownKEK) {
			return nil, ErrUnknownKEK
		}
		return nil, ErrCorruptDelivery
	}
	return plaintext, nil
}

func makeAAD(apiKeyID, userID string, value envelope) []byte {
	payload, _ := json.Marshal(aadFields{ContractVersion: value.ContractVersion, APIKeyID: apiKeyID, UserID: userID, OperationID: value.OperationID, ExpiresAtUnixMS: value.ExpiresAtUnixMS, KEKVersion: value.KEKVersion})
	return payload
}

func encodeEnvelope(value envelope) ([]byte, error) { return json.Marshal(value) }

func decodeEnvelope(payload []byte) (envelope, error) {
	if len(payload) == 0 || len(payload) > maxEnvelopeSize {
		return envelope{}, ErrCorruptDelivery
	}
	var value envelope
	if err := decodeStrict(payload, &value); err != nil {
		return envelope{}, ErrCorruptDelivery
	}
	if value.ContractVersion != ContractVersion || !validIdentifier(value.KEKVersion) || !validIdentifier(value.OperationID) || value.ExpiresAtUnixMS <= 0 || len(value.Nonce) != 12 || len(value.Ciphertext) < 16 {
		return envelope{}, ErrCorruptDelivery
	}
	return value, nil
}

func decodeStrict(payload []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return ErrCorruptDelivery
	}
	return nil
}

func normalizeExpiry(value time.Time) time.Time { return time.UnixMilli(value.UTC().UnixMilli()).UTC() }
