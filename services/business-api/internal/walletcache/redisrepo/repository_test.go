package redisrepo

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/walletcache"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func openTestRepository(t *testing.T) (*Repository, *miniredis.Miniredis, *redis.Client) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return New(client, "una:wallet_balance:", 30*time.Second), server, client
}
func snapshot(version uint64, balance string) walletcache.Snapshot {
	return walletcache.Snapshot{UserID: "0123456789abcdef0123456789abcdef", WalletID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Balance: balance, FreezeBalance: "2.0000", Version: version}
}

func TestApplyRejectsOutOfOrderEvent(t *testing.T) {
	repo, _, client := openTestRepository(t)
	ctx := context.Background()
	if outcome, err := repo.Apply(ctx, snapshot(2, "8.0000"), "event-2"); err != nil || outcome != walletcache.OutcomeApplied {
		t.Fatalf("apply v2 outcome=%v err=%v", outcome, err)
	}
	if outcome, err := repo.Apply(ctx, snapshot(1, "9.0000"), "event-1"); err != nil || outcome != walletcache.OutcomeStale {
		t.Fatalf("apply stale outcome=%v err=%v", outcome, err)
	}
	values, err := client.HGetAll(ctx, repo.Key(snapshot(2, "").UserID)).Result()
	if err != nil || values["version"] != "2" || values["balance"] != "8.0000" {
		t.Fatalf("unexpected cache: %#v err=%v", values, err)
	}
}

func TestApplyReplayRefreshesTTL(t *testing.T) {
	repo, server, _ := openTestRepository(t)
	ctx := context.Background()
	item := snapshot(3, "7.0000")
	if _, err := repo.Apply(ctx, item, "event-3"); err != nil {
		t.Fatal(err)
	}
	server.FastForward(20 * time.Second)
	before := server.TTL(repo.Key(item.UserID))
	outcome, err := repo.Apply(ctx, item, "event-3")
	if err != nil || outcome != walletcache.OutcomeReplay {
		t.Fatalf("outcome=%v err=%v", outcome, err)
	}
	after := server.TTL(repo.Key(item.UserID))
	if !(after > before && after >= 29*time.Second) {
		t.Fatalf("ttl was not refreshed: before=%s after=%s", before, after)
	}
}

func TestApplyDetectsSameVersionConflict(t *testing.T) {
	repo, _, _ := openTestRepository(t)
	ctx := context.Background()
	if _, err := repo.Apply(ctx, snapshot(4, "6.0000"), "event-a"); err != nil {
		t.Fatal(err)
	}
	_, err := repo.Apply(ctx, snapshot(4, "5.0000"), "event-b")
	if !errors.Is(err, walletcache.ErrVersionConflict) {
		t.Fatalf("expected version conflict, got %v", err)
	}
}

func TestApplyReturnsRedisFailure(t *testing.T) {
	repo, server, _ := openTestRepository(t)
	server.Close()
	_, err := repo.Apply(context.Background(), snapshot(1, "1.0000"), "event-1")
	if err == nil {
		t.Fatal("expected redis failure")
	}
}

func TestApplyComparesFullUint64VersionWithoutLuaNumberRounding(t *testing.T) {
	repo, _, client := openTestRepository(t)
	ctx := context.Background()
	newer := snapshot(9007199254740993, "4.0000")
	if outcome, err := repo.Apply(ctx, newer, "event-newer"); err != nil || outcome != walletcache.OutcomeApplied {
		t.Fatalf("apply newer outcome=%v err=%v", outcome, err)
	}
	if outcome, err := repo.Apply(ctx, snapshot(9007199254740992, "5.0000"), "event-older"); err != nil || outcome != walletcache.OutcomeStale {
		t.Fatalf("apply rounded stale outcome=%v err=%v", outcome, err)
	}
	values, err := client.HGetAll(ctx, repo.Key(newer.UserID)).Result()
	if err != nil || values["version"] != "9007199254740993" || values["balance"] != "4.0000" {
		t.Fatalf("unexpected cache: %#v err=%v", values, err)
	}
}
