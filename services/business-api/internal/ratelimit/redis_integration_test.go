//go:build integration

package ratelimit

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/redis/go-redis/v9"
)

// TestFixedWindowRealRedis 验证生产 Redis 实现的 Lua 原子限流语义。
func TestFixedWindowRealRedis(t *testing.T) {
	addr := os.Getenv("REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("REDIS_TEST_ADDR is not set")
	}
	client := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Ping(context.Background()).Err(); err != nil {
		t.Fatal(err)
	}
	limiter, err := New(client, "integration")
	if err != nil {
		t.Fatal(err)
	}
	const total, limit = 1000, 100
	var wg sync.WaitGroup
	var mu sync.Mutex
	allowed := 0
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, callErr := limiter.Take(context.Background(), "same-key", limit, 60)
			if callErr != nil {
				t.Errorf("real Redis take: %v", callErr)
				return
			}
			if result.Allowed {
				mu.Lock()
				allowed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if allowed != limit {
		t.Fatalf("allowed requests = %d, want %d", allowed, limit)
	}
}
