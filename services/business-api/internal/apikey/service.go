package apikey

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

type Service struct {
	repo     Repository
	delivery DeliveryStore
	now      func() time.Time
}

func NewService(repo Repository, delivery DeliveryStore) (*Service, error) {
	if repo == nil || delivery == nil {
		return nil, errors.New("api key dependencies are required")
	}
	return &Service{repo: repo, delivery: delivery, now: time.Now}, nil
}

func (s *Service) Create(ctx context.Context, userID, name string) (Operation, error) {
	userID = strings.TrimSpace(userID)
	name = strings.TrimSpace(name)
	if userID == "" || !validName(name) {
		return Operation{}, fmt.Errorf("%w: name must be 1-100 printable characters", ErrValidation)
	}
	keyID, err := randomID()
	if err != nil {
		return Operation{}, fmt.Errorf("generate API Key id: %w", err)
	}
	operationID, err := randomID()
	if err != nil {
		return Operation{}, fmt.Errorf("generate API Key operation id: %w", err)
	}
	eventID, err := randomID()
	if err != nil {
		return Operation{}, fmt.Errorf("generate API Key event id: %w", err)
	}
	now := s.now().UTC()
	key := APIKey{ID: keyID, UserID: userID, Name: name, ProvisionOperationID: operationID, Status: StatusPending, DeliveryStatus: DeliveryNotReady, CreatedAt: now, UpdatedAt: now}
	event := OutboxEvent{ID: eventID, Type: EventProvisionRequested, ContractVersion: ProvisionContractVersion, APIKeyID: keyID, OperationID: operationID, CreatedAt: now}
	if err := s.repo.CreatePendingWithOutbox(ctx, key, event); err != nil {
		return Operation{}, err
	}
	return Operation{APIKey: key, OperationStatus: OperationPending}, nil
}

func (s *Service) List(ctx context.Context, userID string) ([]APIKey, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, ErrValidation
	}
	return s.repo.ListByUser(ctx, userID)
}

func (s *Service) Get(ctx context.Context, userID, keyID string) (Operation, error) {
	userID = strings.TrimSpace(userID)
	keyID = strings.TrimSpace(keyID)
	if userID == "" || keyID == "" {
		return Operation{}, ErrValidation
	}
	return s.repo.GetOperationByIDAndUserID(ctx, keyID, userID)
}

func (s *Service) Consume(ctx context.Context, userID, keyID string) ([]byte, error) {
	userID = strings.TrimSpace(userID)
	keyID = strings.TrimSpace(keyID)
	if userID == "" || keyID == "" {
		return nil, ErrValidation
	}
	now := s.now().UTC()
	key, err := s.repo.GetByIDAndUserID(ctx, keyID, userID)
	if err != nil {
		return nil, err
	}
	if key.DeliveryStatus == DeliveryExpired {
		return nil, ErrSecretExpired
	}
	if key.Status != StatusActive || key.DeliveryStatus != DeliveryReady {
		return nil, ErrConflict
	}
	if key.DeliveryExpiresAt == nil || !key.DeliveryExpiresAt.After(now) {
		return nil, ErrSecretExpired
	}

	// delivery owner 必须在读取 envelope 后调用 claim，CAS 失败时不得解密或返回密钥。
	secret, err := s.delivery.Consume(ctx, key, func() (bool, error) {
		return s.repo.CompareAndConsumeDelivery(ctx, userID, keyID, s.now().UTC())
	})
	if err == nil {
		return secret, nil
	}
	clear(secret)
	if !errors.Is(err, ErrDeliveryNotFound) {
		return nil, err
	}
	recoveryAt := s.now().UTC()
	if key.DeliveryExpiresAt == nil || !key.DeliveryExpiresAt.After(recoveryAt) {
		return nil, ErrSecretExpired
	}
	eventID, idErr := randomID()
	if idErr != nil {
		return nil, fmt.Errorf("generate API Key recovery event id: %w", idErr)
	}
	event := OutboxEvent{ID: eventID, Type: EventRecoveryRequested, ContractVersion: ProvisionContractVersion, APIKeyID: key.ID, OperationID: key.ProvisionOperationID, CreatedAt: recoveryAt}
	if _, recoveryErr := s.repo.RequestRecoveryWithOutbox(ctx, userID, keyID, event, recoveryAt); recoveryErr != nil {
		return nil, recoveryErr
	}
	return nil, ErrSecretRecoveryPending
}

func (s *Service) Revoke(ctx context.Context, userID, keyID string) (Operation, error) {
	userID = strings.TrimSpace(userID)
	keyID = strings.TrimSpace(keyID)
	if userID == "" || keyID == "" {
		return Operation{}, ErrValidation
	}
	eventID, err := randomID()
	if err != nil {
		return Operation{}, fmt.Errorf("generate API Key revoke event id: %w", err)
	}
	now := s.now().UTC()
	event := OutboxEvent{ID: eventID, Type: EventRevokeRequested, ContractVersion: RevokeContractVersion, APIKeyID: keyID, CreatedAt: now}
	key, err := s.repo.RequestRevocationWithOutbox(ctx, userID, keyID, event, now)
	if err != nil {
		return Operation{}, err
	}
	status := OperationRevocationPending
	if key.Status == StatusRevoked {
		status = OperationRevoked
	}
	return Operation{APIKey: key, OperationStatus: status}, nil
}

func randomID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}

func validName(name string) bool {
	if len([]rune(name)) < 1 || len([]rune(name)) > 100 {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// LookupHash 供网关 lookup/Worker 使用；Business API server 不再持有此密钥。
func LookupHash(secret []byte, raw string) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(raw))
	return hex.EncodeToString(mac.Sum(nil))
}
