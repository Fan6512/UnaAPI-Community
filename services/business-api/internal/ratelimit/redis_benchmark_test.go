package ratelimit

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// BenchmarkLimiterTake 提供固定窗口 Lua 闸门的本地吞吐基线，不代表生产 Redis SLA。
func BenchmarkLimiterTake(b *testing.B) {
	server := miniredis.RunT(b)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	b.Cleanup(func() { _ = client.Close() })
	limiter, err := New(client, "benchmark")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := limiter.Take(context.Background(), "benchmark-key", 1_000_000, 60); err != nil {
				b.Error(err)
			}
		}
	})
}
