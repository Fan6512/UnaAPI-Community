package redisrepo

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/redis/go-redis/v9"
)

type Repository struct {
	client redis.UniversalClient
	prefix string
	now    func() time.Time
}

func New(client redis.UniversalClient, prefix string) *Repository {
	if strings.TrimSpace(prefix) == "" {
		prefix = "una:{admin}:auth:"
	}
	return &Repository{client: client, prefix: prefix, now: time.Now}
}
func NewClient(rawURL string) (*redis.Client, error) {
	options, err := redis.ParseURL(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, errors.New("parse ADMIN_REDIS_URL")
	}
	return redis.NewClient(options), nil
}
func (r *Repository) challengeKey(hash string) string { return r.prefix + "challenge:" + hash }
func (r *Repository) sessionKey(hash string) string   { return r.prefix + "session:" + hash }
func (r *Repository) usedKey(hash string) string      { return r.prefix + "used:" + hash }
func (r *Repository) SaveChallenge(ctx context.Context, value adminauth.Challenge) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	ttl := value.ExpiresAt.Sub(r.now())
	if ttl <= 0 {
		return adminauth.ErrChallengeInvalid
	}
	return r.client.Set(ctx, r.challengeKey(value.TokenHash), payload, ttl).Err()
}
func (r *Repository) ByChallengeHash(ctx context.Context, hash string) (adminauth.Challenge, error) {
	payload, err := r.client.Get(ctx, r.challengeKey(hash)).Bytes()
	if errors.Is(err, redis.Nil) {
		return adminauth.Challenge{}, adminauth.ErrChallengeInvalid
	}
	if err != nil {
		return adminauth.Challenge{}, err
	}
	var value adminauth.Challenge
	if json.Unmarshal(payload, &value) != nil {
		return adminauth.Challenge{}, adminauth.ErrChallengeInvalid
	}
	return value, nil
}

var consumeChallengeScript = redis.NewScript(`
if redis.call('DEL', KEYS[1]) == 1 then return 1 end
return 0
`)

func (r *Repository) ConsumeChallenge(ctx context.Context, hash string) error {
	consumed, err := consumeChallengeScript.Run(ctx, r.client, []string{r.challengeKey(hash)}).Int()
	if err != nil {
		return err
	}
	if consumed != 1 {
		return adminauth.ErrChallengeInvalid
	}
	return nil
}
func (r *Repository) SaveSession(ctx context.Context, value adminauth.RefreshSession) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	ttl := value.ExpiresAt.Sub(r.now())
	if ttl <= 0 {
		return adminauth.ErrRefreshInvalid
	}
	return r.client.Set(ctx, r.sessionKey(value.TokenHash), payload, ttl).Err()
}
func (r *Repository) ByRefreshHash(ctx context.Context, hash string) (adminauth.RefreshSession, error) {
	payload, err := r.client.Get(ctx, r.sessionKey(hash)).Bytes()
	if errors.Is(err, redis.Nil) {
		if used, _ := r.client.Exists(ctx, r.usedKey(hash)).Result(); used > 0 {
			return adminauth.RefreshSession{}, adminauth.ErrRefreshReused
		}
		return adminauth.RefreshSession{}, adminauth.ErrRefreshInvalid
	}
	if err != nil {
		return adminauth.RefreshSession{}, err
	}
	var value adminauth.RefreshSession
	if json.Unmarshal(payload, &value) != nil {
		return adminauth.RefreshSession{}, adminauth.ErrRefreshInvalid
	}
	return value, nil
}

var rotateScript = redis.NewScript(`
local old = redis.call('GET', KEYS[1])
if not old then
  if redis.call('EXISTS', KEYS[2]) == 1 then return -2 end
  return -1
end
if redis.call('EXISTS', KEYS[3]) == 1 then return -3 end
redis.call('DEL', KEYS[1])
redis.call('SET', KEYS[2], '1', 'PX', ARGV[2])
redis.call('SET', KEYS[3], ARGV[1], 'PX', ARGV[2])
return 1
`)

func (r *Repository) RotateSession(ctx context.Context, oldHash string, next adminauth.RefreshSession, _ time.Time) error {
	payload, err := json.Marshal(next)
	if err != nil {
		return err
	}
	ttl := next.ExpiresAt.Sub(r.now())
	if ttl <= 0 {
		return adminauth.ErrRefreshInvalid
	}
	result, err := rotateScript.Run(ctx, r.client, []string{r.sessionKey(oldHash), r.usedKey(oldHash), r.sessionKey(next.TokenHash)}, payload, ttl.Milliseconds()).Int()
	if err != nil {
		return err
	}
	if result == -2 {
		return adminauth.ErrRefreshReused
	}
	if result != 1 {
		return adminauth.ErrRefreshInvalid
	}
	return nil
}
func (r *Repository) RevokeSession(ctx context.Context, hash string, at time.Time) error {
	value, err := r.ByRefreshHash(ctx, hash)
	if err != nil {
		return err
	}
	value.RevokedAt = &at
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	ttl := value.ExpiresAt.Sub(r.now())
	if ttl <= 0 {
		return adminauth.ErrRefreshInvalid
	}
	return r.client.Set(ctx, r.sessionKey(hash), payload, ttl).Err()
}
