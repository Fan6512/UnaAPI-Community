package provision

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/delivery"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/redisrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/newapi"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/outbox"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrInvalidEvent         = errors.New("invalid API Key provision event")
	ErrProvisionInFlight    = errors.New("API Key provision is not terminal")
	ErrGatewayStateConflict = errors.New("API Key gateway tombstone conflicts with active state")
)

const recoveryNotFoundErrorCode = "NEWAPI_RECOVERY_NOT_FOUND"

type Repository interface {
	GetByID(context.Context, string) (apikey.APIKey, error)
	GetProvisionOutboxStatus(context.Context, string) (string, error)
	MarkDeliveryReadyAndActive(context.Context, apikey.Activation) error
	SaveExternalIDForRevocation(context.Context, string, string, string, time.Time) error
	MarkRecoveryExpiredWithOutbox(context.Context, string, string, string, apikey.OutboxEvent, time.Time) error
	MarkDeliveryExpired(context.Context, string, string, string, time.Time) error
	MarkRevoked(context.Context, string, time.Time) error
}

type DeliveryStore interface {
	PutOrReplay(context.Context, delivery.PutCommand) (time.Time, error)
	PutIfAbsent(context.Context, delivery.PutCommand) error
}

type GatewayStore interface {
	Put(context.Context, string, string, apikey.LookupEntry) error
	Revoke(context.Context, string, string, apikey.LookupEntry) error
}

type Config struct {
	Repository  Repository
	NewAPI      newapi.Adapter
	Delivery    DeliveryStore
	Gateway     GatewayStore
	HMACSecret  []byte
	HMACVersion string
	BcryptCost  int
	DeliveryTTL time.Duration
	TokenQuota  int64
	Now         func() time.Time
	NewEventID  func() (string, error)
}

type Handler struct {
	repository  Repository
	newAPI      newapi.Adapter
	delivery    DeliveryStore
	gateway     GatewayStore
	hmacSecret  []byte
	hmacVersion string
	bcryptCost  int
	deliveryTTL time.Duration
	tokenQuota  int64
	now         func() time.Time
	newEventID  func() (string, error)
}

func NewHandler(config Config) (*Handler, error) {
	if config.Repository == nil || config.NewAPI == nil || config.Delivery == nil || config.Gateway == nil || len(config.HMACSecret) < 32 || strings.TrimSpace(config.HMACVersion) == "" || config.BcryptCost < bcrypt.MinCost || config.BcryptCost > bcrypt.MaxCost || config.DeliveryTTL <= 0 || config.TokenQuota <= 0 {
		return nil, errors.New("invalid API Key provision handler config")
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	if config.NewEventID == nil {
		config.NewEventID = randomID
	}
	return &Handler{
		repository: config.Repository, newAPI: config.NewAPI, delivery: config.Delivery, gateway: config.Gateway,
		hmacSecret: append([]byte(nil), config.HMACSecret...), hmacVersion: strings.TrimSpace(config.HMACVersion),
		bcryptCost: config.BcryptCost, deliveryTTL: config.DeliveryTTL, tokenQuota: config.TokenQuota,
		now: config.Now, newEventID: config.NewEventID,
	}, nil
}

func (h *Handler) Handle(ctx context.Context, event outbox.Event) error {
	switch event.EventType {
	case apikey.EventProvisionRequested:
		payload, err := parseProvisionPayload(event)
		if err != nil {
			return err
		}
		return h.provision(ctx, payload)
	case apikey.EventRecoveryRequested:
		payload, err := parseProvisionPayload(event)
		if err != nil {
			return err
		}
		return h.recover(ctx, payload)
	case apikey.EventRevokeRequested:
		payload, err := parseRevokePayload(event)
		if err != nil {
			return err
		}
		return h.revoke(ctx, payload.APIKeyID)
	default:
		return outbox.ErrUnknownEventType
	}
}

type provisionPayload struct {
	ContractVersion string `json:"contract_version"`
	APIKeyID        string `json:"api_key_id"`
	OperationID     string `json:"operation_id"`
}

type revokePayload struct {
	ContractVersion string `json:"contract_version"`
	APIKeyID        string `json:"api_key_id"`
}

func parseProvisionPayload(event outbox.Event) (provisionPayload, error) {
	var payload provisionPayload
	if event.AggregateType != "api_key" || event.AggregateID == "" || decodeStrict(event.Payload, &payload) != nil || payload.ContractVersion != apikey.ProvisionContractVersion || payload.APIKeyID != event.AggregateID || payload.OperationID == "" {
		return provisionPayload{}, ErrInvalidEvent
	}
	return payload, nil
}

func parseRevokePayload(event outbox.Event) (revokePayload, error) {
	var payload revokePayload
	if event.AggregateType != "api_key" || event.AggregateID == "" || decodeStrict(event.Payload, &payload) != nil || payload.ContractVersion != apikey.RevokeContractVersion || payload.APIKeyID != event.AggregateID {
		return revokePayload{}, ErrInvalidEvent
	}
	return payload, nil
}

func decodeStrict(payload []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ErrInvalidEvent
	}
	return nil
}

func (h *Handler) provision(ctx context.Context, payload provisionPayload) error {
	key, err := h.repository.GetByID(ctx, payload.APIKeyID)
	if err != nil {
		return err
	}
	if key.ProvisionOperationID != payload.OperationID {
		return apikey.ErrConflict
	}
	switch key.Status {
	case apikey.StatusRevoked:
		return nil
	case apikey.StatusActive:
		return h.publishActive(ctx, key)
	case apikey.StatusRevocationPending:
		return h.recoverCanceledProvision(ctx, key)
	case apikey.StatusPending:
		// 只有 pending 状态允许创建远端 Token。
	default:
		return apikey.ErrConflict
	}

	token, err := h.newAPI.CreateToken(ctx, h.tokenCommand(key))
	if err != nil {
		if expired := recoveryExpired(err); expired != nil {
			return h.transitionRecoveryExpired(ctx, key, expired.ExternalID)
		}
		return err
	}
	prefix, suffix, err := rawKeyDisplay(token.RawKey)
	if err != nil {
		return err
	}
	secureHash, err := bcrypt.GenerateFromPassword([]byte(token.RawKey), h.bcryptCost)
	if err != nil {
		return errors.New("hash provisioned API Key")
	}
	lookupHash := apikey.LookupHash(h.hmacSecret, token.RawKey)
	expiresAt, err := h.delivery.PutOrReplay(ctx, delivery.PutCommand{
		APIKeyID: key.ID, UserID: key.UserID, OperationID: key.ProvisionOperationID,
		// MySQL TIMESTAMP 仅保留整秒；在生产者处统一精度，避免 Redis 信封与业务状态失配。
		RawKey: []byte(token.RawKey), ExpiresAt: h.currentTime().Truncate(time.Second).Add(h.deliveryTTL),
	})
	if err != nil {
		return err
	}
	err = h.repository.MarkDeliveryReadyAndActive(ctx, apikey.Activation{
		APIKeyID: key.ID, OperationID: key.ProvisionOperationID, KeyPrefix: prefix, KeySuffix: suffix,
		KeyHashSecure: string(secureHash), KeyHashLookup: lookupHash, HMACVersion: h.hmacVersion,
		NewAPITokenID: token.ExternalID, NewAPITokenName: newAPITokenName(key.Name), DeliveryExpiresAt: expiresAt, UpdatedAt: h.currentTime(),
	})
	if err != nil {
		current, readErr := h.repository.GetByID(ctx, key.ID)
		if readErr != nil {
			return errors.Join(err, readErr)
		}
		switch current.Status {
		case apikey.StatusActive:
			return h.publishActive(ctx, current)
		case apikey.StatusRevocationPending:
			return h.repository.SaveExternalIDForRevocation(ctx, key.ID, key.ProvisionOperationID, token.ExternalID, h.currentTime())
		default:
			return err
		}
	}
	key, err = h.repository.GetByID(ctx, key.ID)
	if err != nil {
		return err
	}
	return h.publishActive(ctx, key)
}

func (h *Handler) recoverCanceledProvision(ctx context.Context, key apikey.APIKey) error {
	if key.NewAPITokenID != "" {
		return nil
	}
	token, err := h.newAPI.RecoverToken(ctx, h.tokenCommand(key))
	if errors.Is(err, newapi.ErrNotFound) {
		return nil
	}
	if err != nil {
		if expired := recoveryExpired(err); expired != nil {
			return h.repository.SaveExternalIDForRevocation(ctx, key.ID, key.ProvisionOperationID, expired.ExternalID, h.currentTime())
		}
		return err
	}
	return h.repository.SaveExternalIDForRevocation(ctx, key.ID, key.ProvisionOperationID, token.ExternalID, h.currentTime())
}

func (h *Handler) recover(ctx context.Context, payload provisionPayload) error {
	key, err := h.repository.GetByID(ctx, payload.APIKeyID)
	if err != nil {
		return err
	}
	now := h.currentTime()
	if key.ProvisionOperationID != payload.OperationID || key.Status != apikey.StatusActive || key.DeliveryStatus != apikey.DeliveryReady || key.DeliveryExpiresAt == nil || !key.DeliveryExpiresAt.After(now) {
		return apikey.ErrConflict
	}
	token, err := h.newAPI.RecoverToken(ctx, h.tokenCommand(key))
	if errors.Is(err, newapi.ErrNotFound) {
		return h.repository.MarkDeliveryExpired(ctx, key.ID, key.ProvisionOperationID, recoveryNotFoundErrorCode, now)
	}
	if err != nil {
		if expired := recoveryExpired(err); expired != nil {
			return h.transitionRecoveryExpired(ctx, key, expired.ExternalID)
		}
		return err
	}
	if token.ExternalID != key.NewAPITokenID || bcrypt.CompareHashAndPassword([]byte(key.KeyHashSecure), []byte(token.RawKey)) != nil {
		return apikey.ErrConflict
	}
	lookupHash := apikey.LookupHash(h.hmacSecret, token.RawKey)
	if len(lookupHash) != len(key.KeyHashLookup) || subtle.ConstantTimeCompare([]byte(lookupHash), []byte(key.KeyHashLookup)) != 1 || key.HMACVersion != h.hmacVersion {
		return apikey.ErrConflict
	}
	return h.delivery.PutIfAbsent(ctx, delivery.PutCommand{
		APIKeyID: key.ID, UserID: key.UserID, OperationID: key.ProvisionOperationID,
		RawKey: []byte(token.RawKey), ExpiresAt: *key.DeliveryExpiresAt,
	})
}

func (h *Handler) revoke(ctx context.Context, keyID string) error {
	key, err := h.repository.GetByID(ctx, keyID)
	if err != nil {
		return err
	}
	if key.Status == apikey.StatusRevoked {
		return nil
	}
	if key.Status != apikey.StatusRevocationPending {
		return apikey.ErrConflict
	}
	provisionStatus, err := h.repository.GetProvisionOutboxStatus(ctx, key.ID)
	if err != nil {
		return err
	}
	if provisionStatus != "completed" && provisionStatus != "dead_letter" {
		return errors.Join(outbox.ErrDeferred, ErrProvisionInFlight)
	}
	if key.HMACVersion != "" || key.KeyHashLookup != "" {
		if key.HMACVersion == "" || key.KeyHashLookup == "" {
			return apikey.ErrConflict
		}
		if err := h.gateway.Revoke(ctx, key.HMACVersion, key.KeyHashLookup, lookupEntry(key)); err != nil {
			return err
		}
	}
	externalID := key.NewAPITokenID
	if externalID == "" && provisionStatus == "dead_letter" {
		token, recoverErr := h.newAPI.RecoverToken(ctx, h.tokenCommand(key))
		switch {
		case recoverErr == nil:
			externalID = token.ExternalID
		case errors.Is(recoverErr, newapi.ErrNotFound):
			// dead-letter 后 404 证明没有可恢复的远端 Token。
		case recoveryExpired(recoverErr) != nil:
			externalID = recoveryExpired(recoverErr).ExternalID
		default:
			return recoverErr
		}
		if externalID != "" {
			if err := h.repository.SaveExternalIDForRevocation(ctx, key.ID, key.ProvisionOperationID, externalID, h.currentTime()); err != nil {
				return err
			}
		}
	}
	if externalID != "" {
		if err := h.newAPI.DisableToken(ctx, externalID); err != nil && !errors.Is(err, newapi.ErrNotFound) {
			return err
		}
	}
	return h.repository.MarkRevoked(ctx, key.ID, h.currentTime())
}

func (h *Handler) publishActive(ctx context.Context, key apikey.APIKey) error {
	if key.Status != apikey.StatusActive || key.HMACVersion == "" || key.KeyHashLookup == "" {
		return apikey.ErrConflict
	}
	err := h.gateway.Put(ctx, key.HMACVersion, key.KeyHashLookup, lookupEntry(key))
	if !errors.Is(err, redisrepo.ErrRevokedTombstone) {
		return err
	}
	current, readErr := h.repository.GetByID(ctx, key.ID)
	if readErr != nil {
		return readErr
	}
	if current.Status == apikey.StatusRevocationPending || current.Status == apikey.StatusRevoked {
		return nil
	}
	return ErrGatewayStateConflict
}

func (h *Handler) transitionRecoveryExpired(ctx context.Context, key apikey.APIKey, externalID string) error {
	eventID, err := h.newEventID()
	if err != nil {
		return errors.New("generate API Key revoke event id")
	}
	now := h.currentTime()
	return h.repository.MarkRecoveryExpiredWithOutbox(ctx, key.ID, key.ProvisionOperationID, externalID, apikey.OutboxEvent{
		ID: eventID, Type: apikey.EventRevokeRequested, ContractVersion: apikey.RevokeContractVersion,
		APIKeyID: key.ID, CreatedAt: now,
	}, now)
}

func (h *Handler) tokenCommand(key apikey.APIKey) newapi.CreateTokenCommand {
	return newapi.CreateTokenCommand{IdempotencyKey: key.ProvisionOperationID, UnaUserID: key.UserID, Name: newAPITokenName(key.Name), Quota: h.tokenQuota}
}

func (h *Handler) currentTime() time.Time { return h.now().UTC() }

func lookupEntry(key apikey.APIKey) apikey.LookupEntry {
	return apikey.LookupEntry{APIKeyID: key.ID, UserID: key.UserID, Status: key.Status}
}

func recoveryExpired(err error) *newapi.RecoveryExpiredError {
	var expired *newapi.RecoveryExpiredError
	if errors.As(err, &expired) && expired.ExternalID != "" {
		return expired
	}
	return nil
}

func rawKeyDisplay(raw string) (string, string, error) {
	const prefix = "sk-una-"
	if len(raw) != len(prefix)+48 || !strings.HasPrefix(raw, prefix) {
		return "", "", newapi.ErrInvalidResponse
	}
	for _, char := range raw[len(prefix):] {
		if char < 'a' || char > 'z' {
			if char < 'A' || char > 'Z' {
				if char < '0' || char > '9' {
					return "", "", newapi.ErrInvalidResponse
				}
			}
		}
	}
	return raw[:12], raw[len(raw)-8:], nil
}

func newAPITokenName(name string) string {
	value := []rune(strings.TrimSpace(name))
	if len(value) > 50 {
		value = value[:50]
	}
	return string(value)
}

func randomID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", fmt.Errorf("read random event id: %w", err)
	}
	return hex.EncodeToString(value), nil
}

var _ outbox.Handler = (*Handler)(nil)
