package redisrepo

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache"
	"github.com/redis/go-redis/v9"
)

var applyScript = redis.NewScript(`
local function compare_uint(left, right)
  if string.len(left) > string.len(right) then return 1 end
  if string.len(left) < string.len(right) then return -1 end
  if left > right then return 1 end
  if left < right then return -1 end
  return 0
end

local current = redis.call('HGET', KEYS[1], 'version')
if current then
  local comparison = compare_uint(current, ARGV[5])
  if comparison > 0 then return 0 end
  if comparison == 0 then
    if redis.call('HGET',KEYS[1],'user_id') ~= ARGV[1]
      or redis.call('HGET',KEYS[1],'wallet_id') ~= ARGV[2]
      or redis.call('HGET',KEYS[1],'balance') ~= ARGV[3]
      or redis.call('HGET',KEYS[1],'freeze_balance') ~= ARGV[4] then
      return -1
    end
    redis.call('EXPIRE',KEYS[1],ARGV[7])
    return 2
  end
end
redis.call('HSET',KEYS[1],
  'user_id',ARGV[1], 'wallet_id',ARGV[2], 'balance',ARGV[3],
  'freeze_balance',ARGV[4], 'version',ARGV[5], 'event_id',ARGV[6])
redis.call('EXPIRE',KEYS[1],ARGV[7])
return 1
`)

type Repository struct {
	client redis.UniversalClient
	prefix string
	ttl    time.Duration
}

func New(client redis.UniversalClient, prefix string, ttl time.Duration) *Repository {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		prefix = "una:wallet_balance:"
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	return &Repository{client: client, prefix: prefix, ttl: ttl}
}
func (r *Repository) Key(userID string) string { return r.prefix + userID }
func (r *Repository) Apply(ctx context.Context, snapshot walletcache.Snapshot, eventID string) (walletcache.Outcome, error) {
	if r.client == nil {
		return 0, errors.New("redis client is required")
	}
	if err := walletcache.Validate(snapshot); err != nil {
		return 0, err
	}
	seconds := int64(r.ttl / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	value, err := applyScript.Run(ctx, r.client, []string{r.Key(snapshot.UserID)}, snapshot.UserID, snapshot.WalletID, snapshot.Balance, snapshot.FreezeBalance, strconv.FormatUint(snapshot.Version, 10), eventID, seconds).Int64()
	if err != nil {
		return 0, fmt.Errorf("apply wallet cache snapshot: %w", err)
	}
	switch value {
	case 1:
		return walletcache.OutcomeApplied, nil
	case 2:
		return walletcache.OutcomeReplay, nil
	case 0:
		return walletcache.OutcomeStale, nil
	case -1:
		return 0, walletcache.ErrVersionConflict
	default:
		return 0, fmt.Errorf("unexpected wallet cache result %d", value)
	}
}
