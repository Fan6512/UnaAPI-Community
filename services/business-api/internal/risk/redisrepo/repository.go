package redisrepo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

type Repository struct {
	client redis.UniversalClient
	prefix string
}

func New(client redis.UniversalClient, prefix string) *Repository {
	if prefix == "" {
		prefix = "una:{risk}:"
	}
	return &Repository{client: client, prefix: prefix}
}

var observeScript = redis.NewScript(`
local key=KEYS[1]
local cutoff=ARGV[1]
local score=ARGV[2]
local member=ARGV[3]
local ttl=tonumber(ARGV[4])
redis.call('ZREMRANGEBYSCORE',key,'-inf',cutoff)
redis.call('ZADD',key,score,member)
redis.call('PEXPIRE',key,ttl)
return redis.call('ZCARD',key)
`)
var countScript = redis.NewScript(`
local key=KEYS[1]
redis.call('ZREMRANGEBYSCORE',key,'-inf',ARGV[1])
local count=redis.call('ZCARD',key)
if count==0 then redis.call('DEL',key) else redis.call('PEXPIRE',key,ARGV[2]) end
return count
`)

func (r *Repository) Observe(ctx context.Context, key string, at time.Time, window time.Duration) (int64, error) {
	if window <= 0 {
		return 0, fmt.Errorf("window must be positive")
	}
	score := at.UnixMilli()
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return 0, fmt.Errorf("generate risk counter member: %w", err)
	}
	member := strconv.FormatInt(score, 10) + "-" + hex.EncodeToString(nonce)
	v, err := observeScript.Run(ctx, r.client, []string{r.key(key)}, at.Add(-window).UnixMilli(), score, member, window.Milliseconds()+1000).Int64()
	if err != nil {
		return 0, fmt.Errorf("observe risk counter: %w", err)
	}
	return v, nil
}
func (r *Repository) Count(ctx context.Context, key string, at time.Time, window time.Duration) (int64, error) {
	if window <= 0 {
		return 0, fmt.Errorf("window must be positive")
	}
	v, err := countScript.Run(ctx, r.client, []string{r.key(key)}, at.Add(-window).UnixMilli(), window.Milliseconds()+1000).Int64()
	if err != nil {
		return 0, fmt.Errorf("count risk counter: %w", err)
	}
	return v, nil
}
func (r *Repository) Clear(ctx context.Context, keys ...string) error {
	if len(keys) == 0 {
		return nil
	}
	mapped := make([]string, len(keys))
	for i, k := range keys {
		mapped[i] = r.key(k)
	}
	return r.client.Del(ctx, mapped...).Err()
}
func (r *Repository) Freeze(ctx context.Context, key string, until time.Time) error {
	ttl := time.Until(until)
	if ttl <= 0 {
		return r.client.Del(ctx, r.key(key)).Err()
	}
	return r.client.Set(ctx, r.key(key), until.UTC().Format(time.RFC3339Nano), ttl).Err()
}
func (r *Repository) FrozenUntil(ctx context.Context, key string, at time.Time) (*time.Time, error) {
	value, err := r.client.Get(ctx, r.key(key)).Result()
	if err == redis.Nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	until, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return nil, fmt.Errorf("parse freeze timestamp: %w", err)
	}
	if !until.After(at) {
		_ = r.client.Del(ctx, r.key(key)).Err()
		return nil, nil
	}
	return &until, nil
}
func (r *Repository) ClearFreeze(ctx context.Context, key string) error {
	return r.client.Del(ctx, r.key(key)).Err()
}
func (r *Repository) key(value string) string { return r.prefix + strings.TrimLeft(value, ":") }
