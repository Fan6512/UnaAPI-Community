package redisrepo

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache"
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
  local comparison = compare_uint(current, ARGV[4])
  if comparison > 0 then return 0 end
  if comparison == 0 then
    if redis.call('HGET',KEYS[1],'user_id') ~= ARGV[1]
      or redis.call('HGET',KEYS[1],'status') ~= ARGV[2]
      or redis.call('HGET',KEYS[1],'provisioning_status') ~= ARGV[3] then
      return -1
    end
    redis.call('EXPIRE',KEYS[1],ARGV[6])
    return 2
  end
end
redis.call('HSET',KEYS[1],
  'user_id',ARGV[1], 'status',ARGV[2], 'provisioning_status',ARGV[3],
  'version',ARGV[4], 'event_id',ARGV[5])
redis.call('EXPIRE',KEYS[1],ARGV[6])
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
		prefix = "una:user_status:"
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	return &Repository{client: client, prefix: prefix, ttl: ttl}
}

func (r *Repository) Key(userID string) string { return r.prefix + userID }

func (r *Repository) Apply(ctx context.Context, snapshot usercache.Snapshot, eventID string) (usercache.Outcome, error) {
	if r.client == nil {
		return 0, errors.New("redis client is required")
	}
	if err := usercache.Validate(snapshot); err != nil {
		return 0, err
	}
	seconds := int64(r.ttl / time.Second)
	if seconds < 1 {
		seconds = 1
	}
	value, err := applyScript.Run(ctx, r.client, []string{r.Key(snapshot.UserID)}, snapshot.UserID, snapshot.Status, snapshot.ProvisioningStatus, strconv.FormatUint(snapshot.Version, 10), eventID, seconds).Int64()
	if err != nil {
		return 0, fmt.Errorf("apply user gateway state cache snapshot: %w", err)
	}
	switch value {
	case 1:
		return usercache.OutcomeApplied, nil
	case 2:
		return usercache.OutcomeReplay, nil
	case 0:
		return usercache.OutcomeStale, nil
	case -1:
		return 0, usercache.ErrVersionConflict
	default:
		return 0, fmt.Errorf("unexpected user gateway state cache result %d", value)
	}
}