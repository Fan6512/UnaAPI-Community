package main

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey"
	keyredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/apikey/redisrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/gatewaycache"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache"
	userredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/usercache/redisrepo"
	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache"
	walletredis "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache/redisrepo"
	"github.com/redis/go-redis/v9"
)

func TestProjectionRecoveryRealRedis(t *testing.T) {
	if os.Getenv("UNA_A_ISOLATED_REDIS") != "1" {
		t.Skip("task-owned isolated Redis network namespace required")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("Linux isolated runtime required")
	}
	// The runner joins a task-only Redis container's network namespace; no host port.
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6379", MaxRetries: -1})
	defer client.Close()
	ctx := context.Background()
	prefix := "una:a:" + time.Now().UTC().Format("150405.000000000") + ":"
	readyKey, epochKey := prefix+"ready", prefix+"epoch"
	walletKey, userKey := prefix+"wallet:user", prefix+"user:user"
	lookupKey := prefix + "lookup:v1:" + strings.Repeat("a", 64)
	staleKey := prefix + "lookup:stale"
	defer client.Del(ctx, readyKey, epochKey, walletKey, userKey, lookupKey, staleKey)
	ready, err := gatewaycache.New(client, readyKey, epochKey, "ready")
	if err != nil {
		t.Fatal(err)
	}
	wallets := walletredis.New(client, prefix+"wallet:", time.Minute)
	users := userredis.New(client, prefix+"user:", time.Minute)
	keys := keyredis.New(client, prefix+"lookup:")
	checked := func(run func(context.Context) error) projectionFunc {
		return func(ctx context.Context) (int, error) {
			if n, err := client.Exists(ctx, readyKey).Result(); err != nil || n != 0 {
				t.Fatalf("projection ran with ready open: %d %v", n, err)
			}
			return 1, run(ctx)
		}
	}
	recovery := &projectionRecovery{
		readiness: ready, ttl: time.Minute,
		wallet: checked(func(ctx context.Context) error {
			_, err := wallets.Apply(ctx, walletcache.Snapshot{UserID: "user", WalletID: "wallet", Balance: "1.0000", FreezeBalance: "0.0000", Version: 1}, "rebuild")
			return err
		}),
		user: checked(func(ctx context.Context) error {
			_, err := users.Apply(ctx, usercache.Snapshot{UserID: "user", Status: "active", ProvisioningStatus: "ready", Version: 1}, "rebuild")
			return err
		}),
		key: checked(func(ctx context.Context) error {
			return keys.ReplaceAll(ctx, []apikey.GatewaySnapshot{{APIKeyID: "key", UserID: "user", LookupHash: strings.Repeat("a", 64), HMACVersion: "v1", Status: apikey.StatusActive}})
		}),
	}
	if _, err := ready.PublishReady(ctx); err != nil {
		t.Fatal(err)
	}
	// A real WRONGTYPE failure after the wallet write must keep ready closed.
	if err := client.Set(ctx, userKey, "wrong-type", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := recovery.rebuild(ctx); err == nil {
		t.Fatal("Redis projection failure accepted")
	}
	if n := client.Exists(ctx, readyKey).Val(); n != 0 || !recovery.recovering {
		t.Fatal("incomplete projection reopened ready")
	}
	if err := client.Del(ctx, walletKey, userKey).Err(); err != nil {
		t.Fatal(err)
	}
	if err := client.Set(ctx, staleKey, "stale", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := recovery.refresh(ctx, recovery.user); err != nil {
		t.Fatal(err)
	}
	if n, err := client.Exists(ctx, readyKey, walletKey, userKey, lookupKey).Result(); err != nil || n != 4 || recovery.recovering {
		t.Fatalf("full recovery missing: %d %v", n, err)
	}
	if client.Exists(ctx, staleKey).Val() != 0 || client.Get(ctx, epochKey).Val() != "2" {
		t.Fatal("stale key survived or epoch did not advance")
	}
}
