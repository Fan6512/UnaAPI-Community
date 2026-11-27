package redisrepo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	"github.com/redis/go-redis/v9"
)

var (
	ErrRevokedTombstone = errors.New("api key lookup is revoked")
	ErrInvalidLookup    = errors.New("api key lookup is invalid")
)

var putActiveScript = redis.NewScript(`
local incoming_ok, incoming = pcall(cjson.decode, ARGV[1])
if not incoming_ok or type(incoming) ~= 'table' or incoming.status ~= 'active'
  or type(incoming.api_key_id) ~= 'string' or type(incoming.user_id) ~= 'string' then
  return -1
end
local current = redis.call('GET', KEYS[1])
if current then
  local ok, decoded = pcall(cjson.decode, current)
  if not ok or type(decoded) ~= 'table' or type(decoded.status) ~= 'string'
    or type(decoded.api_key_id) ~= 'string' or type(decoded.user_id) ~= 'string' then
    return -1
  end
  if decoded.status == 'revoked' then
    return 0
  end
  if decoded.status ~= 'active' or decoded.api_key_id ~= incoming.api_key_id or decoded.user_id ~= incoming.user_id then
    return -1
  end
end
redis.call('SET', KEYS[1], ARGV[1])
return 1
`)

type Repository struct {
	client redis.UniversalClient
	prefix string
}

var gatewayHash = regexp.MustCompile(`^[a-f0-9]{64}$`)

func New(client redis.UniversalClient, prefix string) *Repository {
	if strings.TrimSpace(prefix) == "" {
		prefix = "una:{apikey}:lookup:"
	}
	return &Repository{client: client, prefix: prefix}
}
func (r *Repository) Put(ctx context.Context, version, hash string, entry apikey.LookupEntry) error {
	if strings.TrimSpace(version) == "" || strings.TrimSpace(hash) == "" || strings.TrimSpace(entry.APIKeyID) == "" || strings.TrimSpace(entry.UserID) == "" {
		return ErrInvalidLookup
	}
	entry.Status = apikey.StatusActive
	payload, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	result, err := putActiveScript.Run(ctx, r.client, []string{r.key(version, hash)}, payload).Int64()
	if err != nil {
		return fmt.Errorf("write api key lookup: %w", err)
	}
	switch result {
	case 1:
		return nil
	case 0:
		return ErrRevokedTombstone
	default:
		return ErrInvalidLookup
	}
}
func (r *Repository) Revoke(ctx context.Context, version, hash string, entry apikey.LookupEntry) error {
	if strings.TrimSpace(version) == "" || strings.TrimSpace(hash) == "" || strings.TrimSpace(entry.APIKeyID) == "" || strings.TrimSpace(entry.UserID) == "" {
		return ErrInvalidLookup
	}
	entry.Status = apikey.StatusRevoked
	return r.set(ctx, version, hash, entry)
}
func (r *Repository) Delete(ctx context.Context, version, hash string) error {
	return r.client.Del(ctx, r.key(version, hash)).Err()
}

// ReplaceAll 只在网关 ready 门已关闭时调用，先移除旧投影再写入权威全量快照。
func (r *Repository) ReplaceAll(ctx context.Context, snapshots []apikey.GatewaySnapshot) error {
	if r.client == nil {
		return errors.New("redis client is required")
	}
	if err := r.deleteAll(ctx); err != nil {
		return err
	}
	for _, snapshot := range snapshots {
		if err := validateGatewaySnapshot(snapshot); err != nil {
			return err
		}
		entry := apikey.LookupEntry{APIKeyID: snapshot.APIKeyID, UserID: snapshot.UserID, Status: snapshot.Status}
		if err := r.set(ctx, snapshot.HMACVersion, snapshot.LookupHash, entry); err != nil {
			return fmt.Errorf("rebuild API Key lookup %s: %w", snapshot.APIKeyID, err)
		}
	}
	return nil
}

func (r *Repository) deleteAll(ctx context.Context) error {
	var cursor uint64
	pattern := r.prefix + "*"
	for {
		keys, next, err := r.client.Scan(ctx, cursor, pattern, 500).Result()
		if err != nil {
			return fmt.Errorf("scan API Key lookups: %w", err)
		}
		if len(keys) > 0 {
			if err := r.client.Unlink(ctx, keys...).Err(); err != nil {
				return fmt.Errorf("remove stale API Key lookups: %w", err)
			}
		}
		cursor = next
		if cursor == 0 {
			return nil
		}
	}
}

func validateGatewaySnapshot(snapshot apikey.GatewaySnapshot) error {
	if strings.TrimSpace(snapshot.APIKeyID) == "" || strings.TrimSpace(snapshot.UserID) == "" ||
		strings.TrimSpace(snapshot.HMACVersion) == "" || !gatewayHash.MatchString(snapshot.LookupHash) {
		return apikey.ErrValidation
	}
	switch snapshot.Status {
	case apikey.StatusActive, apikey.StatusRevoked:
		return nil
	default:
		return apikey.ErrValidation
	}
}
func (r *Repository) set(ctx context.Context, version, hash string, entry apikey.LookupEntry) error {
	payload, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if err := r.client.Set(ctx, r.key(version, hash), payload, 0).Err(); err != nil {
		return fmt.Errorf("write api key lookup: %w", err)
	}
	return nil
}
func (r *Repository) key(version, hash string) string {
	return r.prefix + strings.TrimSpace(version) + ":" + strings.TrimSpace(hash)
}
