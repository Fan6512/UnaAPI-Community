package delivery

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
)

type Store struct {
	client  redis.UniversalClient
	keyring Keyring
	logger  Logger
	now     func() time.Time
}

func NewStore(client redis.UniversalClient, keyring Keyring, config Config) (*Store, error) {
	if client == nil || !validIdentifier(keyring.CurrentVersion()) {
		return nil, ErrInvalidDelivery
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	return &Store{client: client, keyring: keyring, logger: config.Logger, now: config.Now}, nil
}

func NewClient(rawURL string) (*redis.Client, error) {
	options, err := redis.ParseURL(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, errors.New("parse API_KEY_DELIVERY_REDIS_URL")
	}
	return redis.NewClient(options), nil
}

func (s *Store) PutIfAbsent(ctx context.Context, command PutCommand) error {
	_, err := s.put(ctx, command, false)
	return err
}

// PutOrReplay 供 provision 首写使用；重试命中既有 envelope 时返回原 expiry，绝不延长交付窗口。
func (s *Store) PutOrReplay(ctx context.Context, command PutCommand) (time.Time, error) {
	return s.put(ctx, command, true)
}

func (s *Store) put(ctx context.Context, command PutCommand, acceptExistingExpiry bool) (time.Time, error) {
	command.APIKeyID = strings.TrimSpace(command.APIKeyID)
	command.UserID = strings.TrimSpace(command.UserID)
	command.OperationID = strings.TrimSpace(command.OperationID)
	command.ExpiresAt = normalizeExpiry(command.ExpiresAt)
	if !validIdentifier(command.APIKeyID) || !validIdentifier(command.UserID) || !validIdentifier(command.OperationID) || !validRawKey(command.RawKey) {
		return time.Time{}, ErrInvalidDelivery
	}
	if !command.ExpiresAt.After(s.now().UTC()) {
		return time.Time{}, apikey.ErrSecretExpired
	}
	value, err := s.keyring.seal(command)
	if err != nil {
		return time.Time{}, err
	}
	payload, err := encodeEnvelope(value)
	if err != nil {
		return time.Time{}, ErrCorruptDelivery
	}
	key := s.redisKey(command.APIKeyID)
	for attempt := 0; attempt < 2; attempt++ {
		inserted, err := s.setNX(ctx, key, payload, command.ExpiresAt)
		if err != nil {
			return time.Time{}, err
		}
		if inserted {
			return command.ExpiresAt, nil
		}
		existing, err := s.client.Get(ctx, key).Bytes()
		if errors.Is(err, redis.Nil) {
			continue
		}
		if err != nil {
			return time.Time{}, fmt.Errorf("read API Key delivery: %w", err)
		}
		expiresAt, err := s.verifyReplay(ctx, key, command, existing, acceptExistingExpiry)
		if err != nil {
			return time.Time{}, err
		}
		return expiresAt, nil
	}
	return time.Time{}, errors.New("API Key delivery changed during idempotent write")
}

func (s *Store) setNX(ctx context.Context, key string, payload []byte, expiresAt time.Time) (bool, error) {
	result, err := s.client.SetArgs(ctx, key, payload, redis.SetArgs{Mode: "NX", ExpireAt: expiresAt}).Result()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("write API Key delivery: %w", err)
	}
	if result != "OK" {
		return false, errors.New("write API Key delivery returned an invalid result")
	}
	return true, nil
}

func (s *Store) verifyReplay(ctx context.Context, redisKey string, command PutCommand, payload []byte, acceptExistingExpiry bool) (time.Time, error) {
	value, err := decodeEnvelope(payload)
	if err != nil {
		return time.Time{}, err
	}
	expiresAt := time.UnixMilli(value.ExpiresAtUnixMS).UTC()
	if value.OperationID != command.OperationID || !acceptExistingExpiry && !expiresAt.Equal(command.ExpiresAt) {
		return time.Time{}, ErrDeliveryMismatch
	}
	if !expiresAt.After(s.now().UTC()) {
		return time.Time{}, apikey.ErrSecretExpired
	}
	plaintext, err := s.keyring.open(command.APIKeyID, command.UserID, value)
	if err != nil {
		return time.Time{}, err
	}
	defer clear(plaintext)
	if len(plaintext) != len(command.RawKey) || subtle.ConstantTimeCompare(plaintext, command.RawKey) != 1 {
		return time.Time{}, ErrDeliveryMismatch
	}
	ttl, err := s.client.PTTL(ctx, redisKey).Result()
	if err != nil {
		return time.Time{}, fmt.Errorf("read API Key delivery TTL: %w", err)
	}
	if ttl == -2*time.Nanosecond {
		return time.Time{}, apikey.ErrDeliveryNotFound
	}
	if ttl <= 0 || ttl > expiresAt.Sub(s.now().UTC())+time.Second {
		return time.Time{}, ErrDeliveryMismatch
	}
	return expiresAt, nil
}

func (s *Store) Consume(ctx context.Context, key apikey.APIKey, claim func() (bool, error)) ([]byte, error) {
	if !validIdentifier(key.ID) || !validIdentifier(key.UserID) || !validIdentifier(key.ProvisionOperationID) || key.DeliveryExpiresAt == nil || claim == nil {
		return nil, ErrInvalidDelivery
	}
	payload, err := s.client.Get(ctx, s.redisKey(key.ID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, apikey.ErrDeliveryNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read API Key delivery: %w", err)
	}
	won, err := claim()
	if err != nil {
		return nil, err
	}
	if !won {
		return nil, apikey.ErrConflict
	}
	value, err := decodeEnvelope(payload)
	if err != nil {
		return nil, err
	}
	expiresAt := normalizeExpiry(*key.DeliveryExpiresAt)
	if value.OperationID != key.ProvisionOperationID || value.ExpiresAtUnixMS != expiresAt.UnixMilli() {
		return nil, ErrDeliveryMismatch
	}
	plaintext, err := s.keyring.open(key.ID, key.UserID, value)
	if err != nil {
		return nil, err
	}
	if !validRawKey(plaintext) || key.KeyHashSecure == "" || bcrypt.CompareHashAndPassword([]byte(key.KeyHashSecure), plaintext) != nil {
		clear(plaintext)
		return nil, ErrDeliveryMismatch
	}
	if err := s.client.Del(ctx, s.redisKey(key.ID)).Err(); err != nil && s.logger != nil {
		// 删除失败不能重新开放 MySQL 展示权，只记录稳定告警并依赖 TTL 清理。
		s.logger.Printf("api_key_delivery_delete_failed api_key_id=%s", key.ID)
	}
	return plaintext, nil
}

func (s *Store) redisKey(apiKeyID string) string {
	return DefaultPrefix + "{" + apiKeyID + "}"
}

var _ apikey.DeliveryStore = (*Store)(nil)
