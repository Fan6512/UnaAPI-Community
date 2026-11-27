package gatewaycache

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/redis/go-redis/v9"
)

var publishReadyScript = redis.NewScript(`
local epoch = redis.call('INCR', KEYS[1])
redis.call('SET', KEYS[2], ARGV[1])
return epoch
`)

// Readiness 是 Redis 派生缓存的唯一就绪标记发布者。
type Readiness struct {
	client     redis.UniversalClient
	readyKey   string
	epochKey   string
	readyValue string
}

func New(client redis.UniversalClient, readyKey, epochKey, readyValue string) (*Readiness, error) {
	if client == nil || !validKey(readyKey) || !validKey(epochKey) || readyKey == epochKey || strings.TrimSpace(readyValue) == "" {
		return nil, errors.New("gateway readiness configuration is invalid")
	}
	return &Readiness{client: client, readyKey: readyKey, epochKey: epochKey, readyValue: readyValue}, nil
}

// MarkNotReady 在任何全量重建或协调错误前关闭网关，确保鉴权路径 fail-closed。
func (r *Readiness) MarkNotReady(ctx context.Context) error {
	if err := r.client.Del(ctx, r.readyKey).Err(); err != nil {
		return fmt.Errorf("mark gateway cache not ready: %w", err)
	}
	return nil
}

// PublishReady 原子地递增 epoch 并发布 ready，网关不会观察到半完成的发布状态。
func (r *Readiness) PublishReady(ctx context.Context) (int64, error) {
	epoch, err := publishReadyScript.Run(ctx, r.client, []string{r.epochKey, r.readyKey}, r.readyValue).Int64()
	if err != nil {
		return 0, fmt.Errorf("publish gateway cache ready: %w", err)
	}
	if epoch < 1 {
		return 0, errors.New("gateway cache epoch is invalid")
	}
	return epoch, nil
}

func validKey(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && len(value) <= 512 && !strings.ContainsAny(value, " \t\r\n\x00")
}
