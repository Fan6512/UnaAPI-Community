package redisrepo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/redis/go-redis/v9"
)

const defaultPrefix = "una:{auth}:"

type Repository struct {
	client redis.UniversalClient
	prefix string
}

func New(client redis.UniversalClient, prefix string) *Repository {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		prefix = defaultPrefix
	}
	return &Repository{client: client, prefix: prefix}
}

func NewClient(rawURL string) (*redis.Client, error) {
	options, err := redis.ParseURL(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse REDIS_URL: %w", err)
	}
	return redis.NewClient(options), nil
}

func (r *Repository) Save(ctx context.Context, session auth.RefreshSession) error {
	if session.TokenHash == "" || session.FamilyID == "" || !session.ExpiresAt.After(time.Now()) {
		return auth.ErrInvalidToken
	}
	result, err := saveScript.Run(ctx, r.client, []string{r.sessionKey(session.TokenHash), r.familyKey(session.FamilyID)},
		session.TokenHash, session.FamilyID, session.UserID, session.TokenVersion, session.ExpiresAt.UnixMilli()).Int()
	if err != nil {
		return fmt.Errorf("save refresh session: %w", err)
	}
	if result != 1 {
		return fmt.Errorf("save refresh session: unexpected result %d", result)
	}
	return nil
}

func (r *Repository) SaveWeChatState(ctx context.Context, state, returnPath string, expiresAt time.Time) error {
	if strings.TrimSpace(state) == "" || strings.TrimSpace(returnPath) == "" || !expiresAt.After(time.Now()) {
		return auth.ErrOAuthState
	}
	ttl := time.Until(expiresAt)
	if ttl <= 0 {
		return auth.ErrOAuthState
	}
	if err := r.client.Set(ctx, r.wechatStateKey(state), returnPath, ttl).Err(); err != nil {
		return fmt.Errorf("save wechat oauth state: %w", err)
	}
	return nil
}

func (r *Repository) ConsumeWeChatState(ctx context.Context, state string, _ time.Time) (string, error) {
	if strings.TrimSpace(state) == "" {
		return "", auth.ErrNotFound
	}
	value, err := r.client.GetDel(ctx, r.wechatStateKey(state)).Result()
	if err == redis.Nil {
		return "", auth.ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("consume wechat oauth state: %w", err)
	}
	return value, nil
}

func (r *Repository) ByHash(ctx context.Context, hash string) (auth.RefreshSession, error) {
	values, err := r.client.HGetAll(ctx, r.sessionKey(hash)).Result()
	if err != nil {
		return auth.RefreshSession{}, fmt.Errorf("load refresh session: %w", err)
	}
	if len(values) == 0 {
		return auth.RefreshSession{}, auth.ErrNotFound
	}
	version, err := strconv.ParseInt(values["token_version"], 10, 64)
	if err != nil {
		return auth.RefreshSession{}, fmt.Errorf("decode refresh token version: %w", err)
	}
	expiresAt, err := parseMillis(values["expires_at"])
	if err != nil {
		return auth.RefreshSession{}, fmt.Errorf("decode refresh expiry: %w", err)
	}
	var revokedAt *time.Time
	if values["revoked_at"] != "" {
		value, parseErr := parseMillis(values["revoked_at"])
		if parseErr != nil {
			return auth.RefreshSession{}, fmt.Errorf("decode refresh revocation: %w", parseErr)
		}
		revokedAt = &value
	}
	return auth.RefreshSession{
		TokenHash: hash, FamilyID: values["family_id"], UserID: values["user_id"],
		TokenVersion: version, ExpiresAt: expiresAt, RevokedAt: revokedAt,
	}, nil
}

func (r *Repository) Rotate(ctx context.Context, oldHash string, next auth.RefreshSession, at time.Time) error {
	if oldHash == "" || next.TokenHash == "" || next.FamilyID == "" || next.UserID == "" || !next.ExpiresAt.After(at) {
		return auth.ErrInvalidToken
	}
	result, err := rotateScript.Run(ctx, r.client,
		[]string{r.sessionKey(oldHash), r.sessionKey(next.TokenHash), r.familyKey(next.FamilyID)},
		at.UnixMilli(), next.TokenHash, next.FamilyID, next.UserID, next.TokenVersion, next.ExpiresAt.UnixMilli(), r.sessionPrefix()).Int()
	if err != nil {
		return fmt.Errorf("rotate refresh session: %w", err)
	}
	switch result {
	case 1:
		return nil
	case 2:
		return auth.ErrRefreshReused
	default:
		return auth.ErrInvalidToken
	}
}

func (r *Repository) Revoke(ctx context.Context, hash string, at time.Time) error {
	result, err := revokeScript.Run(ctx, r.client, []string{r.sessionKey(hash)}, at.UnixMilli()).Int()
	if err != nil {
		return fmt.Errorf("revoke refresh session: %w", err)
	}
	if result == 0 {
		return auth.ErrNotFound
	}
	return nil
}

func (r *Repository) RevokeFamily(ctx context.Context, familyID string, at time.Time) error {
	result, err := revokeFamilyScript.Run(ctx, r.client, []string{r.familyKey(familyID)}, at.UnixMilli(), r.sessionPrefix()).Int()
	if err != nil {
		return fmt.Errorf("revoke refresh family: %w", err)
	}
	if result == 0 {
		return auth.ErrNotFound
	}
	return nil
}

func (r *Repository) SaveEmailVerification(ctx context.Context, challenge auth.EmailVerificationChallenge, cooldown time.Duration) error {
	if challenge.Email == "" || challenge.CodeHash == "" || challenge.AttemptsRemaining < 1 || !challenge.ExpiresAt.After(time.Now()) || cooldown <= 0 {
		return auth.ErrInvalidVerifyCode
	}
	result, err := saveEmailVerificationScript.Run(ctx, r.client, []string{r.emailVerificationKey(challenge.Email), r.emailVerificationCooldownKey(challenge.Email), r.emailVerificationLockoutKey(challenge.Email)}, challenge.CodeHash, challenge.AttemptsRemaining, challenge.ExpiresAt.UnixMilli(), cooldown.Milliseconds()).Int()
	if err != nil {
		return fmt.Errorf("save email verification: %w", err)
	}
	if result == -1 {
		return auth.ErrVerifyCodeLocked
	}
	if result == 0 {
		return auth.ErrRateLimited
	}
	return nil
}

func (r *Repository) ConsumeEmailVerification(ctx context.Context, email, codeHash string, at time.Time, lockout time.Duration) error {
	if lockout <= 0 {
		return auth.ErrInvalidVerifyCode
	}
	result, err := consumeEmailVerificationScript.Run(ctx, r.client, []string{r.emailVerificationKey(email), r.emailVerificationLockoutKey(email)}, codeHash, at.UnixMilli(), lockout.Milliseconds()).Int()
	if err != nil {
		return fmt.Errorf("consume email verification: %w", err)
	}
	switch result {
	case 1:
		return nil
	case -1:
		return auth.ErrVerifyCodeLocked
	default:
		return auth.ErrInvalidVerifyCode
	}
}

func (r *Repository) DeleteEmailVerification(ctx context.Context, email string) error {
	if err := r.client.Del(ctx, r.emailVerificationKey(email), r.emailVerificationCooldownKey(email)).Err(); err != nil {
		return fmt.Errorf("delete email verification: %w", err)
	}
	return nil
}

func (r *Repository) SavePasswordReset(ctx context.Context, challenge auth.PasswordResetChallenge, cooldown time.Duration) error {
	if challenge.TokenHash == "" || challenge.UserID == "" || challenge.Email == "" || !challenge.ExpiresAt.After(time.Now()) || cooldown <= 0 {
		return auth.ErrInvalidResetToken
	}
	result, err := savePasswordResetScript.Run(ctx, r.client, []string{r.passwordResetKey(challenge.TokenHash), r.passwordResetActiveKey(challenge.Email), r.passwordResetCooldownKey(challenge.Email)}, challenge.TokenHash, challenge.UserID, challenge.Email, challenge.ExpiresAt.UnixMilli(), cooldown.Milliseconds(), r.passwordResetPrefix()).Int()
	if err != nil {
		return fmt.Errorf("save password reset: %w", err)
	}
	if result == 0 {
		return auth.ErrRateLimited
	}
	return nil
}

func (r *Repository) ConsumePasswordReset(ctx context.Context, tokenHash string, at time.Time) (auth.PasswordResetChallenge, error) {
	values, err := consumePasswordResetScript.Run(ctx, r.client, []string{r.passwordResetKey(tokenHash)}, at.UnixMilli()).StringSlice()
	if err == redis.Nil || len(values) == 0 {
		return auth.PasswordResetChallenge{}, auth.ErrInvalidResetToken
	}
	if err != nil {
		return auth.PasswordResetChallenge{}, fmt.Errorf("consume password reset: %w", err)
	}
	if len(values) != 3 {
		return auth.PasswordResetChallenge{}, auth.ErrInvalidResetToken
	}
	expiresAt, err := parseMillis(values[2])
	if err != nil {
		return auth.PasswordResetChallenge{}, fmt.Errorf("decode password reset expiry: %w", err)
	}
	return auth.PasswordResetChallenge{TokenHash: tokenHash, UserID: values[0], Email: values[1], ExpiresAt: expiresAt}, nil
}

func (r *Repository) DeletePasswordReset(ctx context.Context, tokenHash string) error {
	if _, err := deletePasswordResetScript.Run(ctx, r.client, []string{r.passwordResetKey(tokenHash)}).Result(); err != nil {
		return fmt.Errorf("delete password reset: %w", err)
	}
	return nil
}

func digestKey(value string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(value))))
	return hex.EncodeToString(sum[:])
}

func (r *Repository) emailVerificationKey(email string) string {
	return r.prefix + "email-verify:" + digestKey(email)
}
func (r *Repository) emailVerificationCooldownKey(email string) string {
	return r.prefix + "email-verify-cooldown:" + digestKey(email)
}
func (r *Repository) emailVerificationLockoutKey(email string) string {
	return r.prefix + "email-verify-lockout:" + digestKey(email)
}
func (r *Repository) passwordResetPrefix() string         { return r.prefix + "password-reset:" }
func (r *Repository) passwordResetKey(hash string) string { return r.passwordResetPrefix() + hash }
func (r *Repository) passwordResetActiveKey(email string) string {
	return r.prefix + "password-reset-active:" + digestKey(email)
}
func (r *Repository) passwordResetCooldownKey(email string) string {
	return r.prefix + "password-reset-cooldown:" + digestKey(email)
}

func (r *Repository) sessionPrefix() string              { return r.prefix + "session:" }
func (r *Repository) sessionKey(hash string) string      { return r.sessionPrefix() + hash }
func (r *Repository) familyKey(id string) string         { return r.prefix + "family:" + id }
func (r *Repository) wechatStateKey(state string) string { return r.prefix + "wechat-state:" + state }

func parseMillis(value string) (time.Time, error) {
	millis, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return time.Time{}, err
	}
	return time.UnixMilli(millis).UTC(), nil
}

var saveScript = redis.NewScript(`
redis.call('HSET', KEYS[1],
  'family_id', ARGV[2],
  'user_id', ARGV[3],
  'token_version', ARGV[4],
  'expires_at', ARGV[5],
  'revoked_at', '')
redis.call('SADD', KEYS[2], ARGV[1])
redis.call('PEXPIREAT', KEYS[1], ARGV[5])
redis.call('PEXPIREAT', KEYS[2], ARGV[5])
return 1
`)

var rotateScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then
  return 0
end
if redis.call('HGET', KEYS[1], 'family_id') ~= ARGV[3] then
  return 0
end
if redis.call('HGET', KEYS[1], 'user_id') ~= ARGV[4] then
  return 0
end
if redis.call('HGET', KEYS[1], 'token_version') ~= ARGV[5] then
  return 0
end
if redis.call('EXISTS', KEYS[2]) == 1 then
  return 0
end
local revoked = redis.call('HGET', KEYS[1], 'revoked_at')
if revoked and revoked ~= '' then
  local members = redis.call('SMEMBERS', KEYS[3])
  for _, hash in ipairs(members) do
    local key = ARGV[7] .. hash
    if redis.call('EXISTS', key) == 1 then
      redis.call('HSET', key, 'revoked_at', ARGV[1])
    end
  end
  return 2
end
local expires_at = tonumber(redis.call('HGET', KEYS[1], 'expires_at') or '0')
if expires_at <= tonumber(ARGV[1]) then
  return 0
end
redis.call('HSET', KEYS[1], 'revoked_at', ARGV[1])
redis.call('HSET', KEYS[2],
  'family_id', ARGV[3],
  'user_id', ARGV[4],
  'token_version', ARGV[5],
  'expires_at', ARGV[6],
  'revoked_at', '')
redis.call('SADD', KEYS[3], ARGV[2])
redis.call('PEXPIREAT', KEYS[2], ARGV[6])
local desired_ttl = tonumber(ARGV[6]) - tonumber(ARGV[1])
local current_ttl = redis.call('PTTL', KEYS[3])
if current_ttl < desired_ttl then
  redis.call('PEXPIREAT', KEYS[3], ARGV[6])
end
return 1
`)

var revokeScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then
  return 0
end
redis.call('HSET', KEYS[1], 'revoked_at', ARGV[1])
return 1
`)

var revokeFamilyScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then
  return 0
end
local members = redis.call('SMEMBERS', KEYS[1])
for _, hash in ipairs(members) do
  local key = ARGV[2] .. hash
  if redis.call('EXISTS', key) == 1 then
    redis.call('HSET', key, 'revoked_at', ARGV[1])
  end
end
return 1
`)

var _ auth.SessionRepository = (*Repository)(nil)
var _ auth.WeChatStateRepository = (*Repository)(nil)

var saveEmailVerificationScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[3]) == 1 then
  return -1
end
if redis.call('EXISTS', KEYS[2]) == 1 then
  return 0
end
redis.call('HSET', KEYS[1], 'code_hash', ARGV[1], 'attempts', ARGV[2], 'expires_at', ARGV[3])
redis.call('PEXPIREAT', KEYS[1], ARGV[3])
redis.call('SET', KEYS[2], '1', 'PX', ARGV[4])
return 1
`)

var consumeEmailVerificationScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[2]) == 1 then
  return -1
end
if redis.call('EXISTS', KEYS[1]) == 0 then
  return 0
end
local expires_at = tonumber(redis.call('HGET', KEYS[1], 'expires_at') or '0')
if expires_at <= tonumber(ARGV[2]) then
  redis.call('DEL', KEYS[1])
  return 0
end
local attempts = tonumber(redis.call('HGET', KEYS[1], 'attempts') or '0')
if attempts <= 0 then
  redis.call('DEL', KEYS[1])
  redis.call('SET', KEYS[2], '1', 'PX', ARGV[3])
  return -1
end
if redis.call('HGET', KEYS[1], 'code_hash') == ARGV[1] then
  redis.call('DEL', KEYS[1])
  return 1
end
attempts = attempts - 1
if attempts <= 0 then
  redis.call('DEL', KEYS[1])
  redis.call('SET', KEYS[2], '1', 'PX', ARGV[3])
  return -1
end
redis.call('HSET', KEYS[1], 'attempts', attempts)
return 0
`)

var savePasswordResetScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[3]) == 1 then
  return 0
end
local previous_hash = redis.call('GET', KEYS[2])
if previous_hash and previous_hash ~= '' then
  redis.call('DEL', ARGV[6] .. previous_hash)
end
redis.call('HSET', KEYS[1], 'user_id', ARGV[2], 'email', ARGV[3], 'expires_at', ARGV[4], 'active_key', KEYS[2], 'cooldown_key', KEYS[3])
redis.call('PEXPIREAT', KEYS[1], ARGV[4])
redis.call('SET', KEYS[2], ARGV[1])
redis.call('PEXPIREAT', KEYS[2], ARGV[4])
redis.call('SET', KEYS[3], '1', 'PX', ARGV[5])
return 1
`)

var deletePasswordResetScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then
  return 0
end
local active_key = redis.call('HGET', KEYS[1], 'active_key')
local cooldown_key = redis.call('HGET', KEYS[1], 'cooldown_key')
redis.call('DEL', KEYS[1])
if active_key and active_key ~= '' then redis.call('DEL', active_key) end
if cooldown_key and cooldown_key ~= '' then redis.call('DEL', cooldown_key) end
return 1
`)

var consumePasswordResetScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then
  return nil
end
local expires_at = tonumber(redis.call('HGET', KEYS[1], 'expires_at') or '0')
if expires_at <= tonumber(ARGV[1]) then
  local active_key = redis.call('HGET', KEYS[1], 'active_key')
  redis.call('DEL', KEYS[1])
  if active_key and active_key ~= '' then redis.call('DEL', active_key) end
  return nil
end
local user_id = redis.call('HGET', KEYS[1], 'user_id')
local email = redis.call('HGET', KEYS[1], 'email')
local active_key = redis.call('HGET', KEYS[1], 'active_key')
redis.call('DEL', KEYS[1])
if active_key and active_key ~= '' then redis.call('DEL', active_key) end
return {user_id, email, tostring(expires_at)}
`)

var _ auth.VerificationRepository = (*Repository)(nil)
