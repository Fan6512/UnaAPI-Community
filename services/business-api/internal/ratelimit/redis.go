package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

// fixedWindowScript 保留 NewAPI 已验证的固定窗口原子语义。
// 固定窗口在边界处可能产生短时突发，改变算法会改变外部限流行为。
const fixedWindowScript = `
local count = redis.call('INCR', KEYS[1])
if count == 1 then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
end
local ttl = redis.call('TTL', KEYS[1])
if ttl < 0 then
  redis.call('EXPIRE', KEYS[1], ARGV[2])
  ttl = redis.call('TTL', KEYS[1])
end
if count > tonumber(ARGV[1]) then
  return {0, count, ttl}
end
return {1, count, ttl}
`

var fixedWindow = redis.NewScript(fixedWindowScript)

type Result struct {
	Allowed    bool
	Count      int64
	RetryAfter int64
}

type Limiter struct {
	client    redis.UniversalClient
	namespace string
}

func New(client redis.UniversalClient, namespace string) (*Limiter, error) {
	if client == nil {
		return nil, errors.New("ratelimit redis client is required")
	}
	namespace = strings.TrimSpace(namespace)
	if namespace == "" {
		namespace = "una:ratelimit:v1"
	}
	return &Limiter{client: client, namespace: namespace}, nil
}

func (l *Limiter) Take(ctx context.Context, key string, maxRequests int, durationSeconds int64) (Result, error) {
	if l == nil || l.client == nil {
		return Result{}, errors.New("ratelimit redis client is not initialized")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return Result{}, errors.New("rate limit key is empty")
	}
	if maxRequests <= 0 || durationSeconds <= 0 {
		return Result{}, errors.New("rate limit bounds must be positive")
	}
	values, err := fixedWindow.Run(ctx, l.client, []string{l.Key(key)}, maxRequests, durationSeconds).Slice()
	if err != nil {
		return Result{}, err
	}
	if len(values) != 3 {
		return Result{}, fmt.Errorf("unexpected Redis rate limit reply length %d", len(values))
	}
	allowed, err := replyInteger(values[0])
	if err != nil {
		return Result{}, err
	}
	count, err := replyInteger(values[1])
	if err != nil {
		return Result{}, err
	}
	ttl, err := replyInteger(values[2])
	if err != nil {
		return Result{}, err
	}
	return Result{Allowed: allowed == 1, Count: count, RetryAfter: ttl}, nil
}

func (l *Limiter) Key(key string) string {
	return l.namespace + ":" + strings.TrimSpace(key)
}

func Middleware(l *Limiter, maxRequests int, durationSeconds int64, key func(*gin.Context) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if key == nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"code": "INTERNAL_ERROR", "message": "服务暂时不可用"})
			return
		}
		result, err := l.Take(c.Request.Context(), key(c), maxRequests, durationSeconds)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"code": "INTERNAL_ERROR", "message": "服务暂时不可用"})
			return
		}
		if !result.Allowed {
			if result.RetryAfter > 0 {
				c.Header("Retry-After", strconv.FormatInt(result.RetryAfter, 10))
			}
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"code": "RATE_LIMIT_EXCEEDED", "message": "请求过于频繁，请稍后再试"})
			return
		}
		c.Next()
	}
}

func replyInteger(value any) (int64, error) {
	switch value := value.(type) {
	case int64:
		return value, nil
	case int:
		return int64(value), nil
	case string:
		return strconv.ParseInt(value, 10, 64)
	case []byte:
		return strconv.ParseInt(string(value), 10, 64)
	default:
		return 0, fmt.Errorf("unexpected Redis integer reply type %T", value)
	}
}
