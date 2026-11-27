package redisrepo

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestSlidingWindowAndExpiry(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	repo := New(client, "una:{risk}:")
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	if n, err := repo.Observe(ctx, "counter:test", now, time.Hour); err != nil || n != 1 {
		t.Fatalf("observe 1 = %d, %v", n, err)
	}
	if n, err := repo.Observe(ctx, "counter:test", now.Add(time.Second), time.Hour); err != nil || n != 2 {
		t.Fatalf("observe 2 = %d, %v", n, err)
	}
	if n, err := repo.Count(ctx, "counter:test", now.Add(time.Hour), time.Hour); err != nil || n != 1 {
		t.Fatalf("count boundary = %d, %v", n, err)
	}
	server.FastForward(time.Hour + 2*time.Second)
	if server.Exists("una:{risk}:counter:test") {
		t.Fatal("counter key did not expire")
	}
}

func TestFreezeLifecycle(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	repo := New(client, "p:")
	ctx := context.Background()
	now := time.Now().UTC()
	until := now.Add(time.Minute)
	if err := repo.Freeze(ctx, "freeze:x", until); err != nil {
		t.Fatal(err)
	}
	got, err := repo.FrozenUntil(ctx, "freeze:x", now)
	if err != nil || got == nil {
		t.Fatalf("frozen until = %v, %v", got, err)
	}
	if err := repo.ClearFreeze(ctx, "freeze:x"); err != nil {
		t.Fatal(err)
	}
	got, err = repo.FrozenUntil(ctx, "freeze:x", now)
	if err != nil || got != nil {
		t.Fatalf("freeze not cleared: %v, %v", got, err)
	}
}
