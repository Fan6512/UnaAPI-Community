package redisrepo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
)

func TestRedisIntegrationRotationAndReuseDetection(t *testing.T) {
	rawURL := os.Getenv("UNA_TEST_REDIS_URL")
	if rawURL == "" {
		t.Skip("UNA_TEST_REDIS_URL is not configured")
	}
	client, err := NewClient(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	prefix := fmt.Sprintf("una:test:{auth-%d}:", time.Now().UnixNano())
	repo := New(client, prefix)
	t.Cleanup(func() {
		keys, _, _ := client.Scan(context.Background(), 0, prefix+"*", 100).Result()
		if len(keys) > 0 {
			_ = client.Del(context.Background(), keys...).Err()
		}
	})
	now := time.Now().UTC().Truncate(time.Millisecond)
	current := auth.RefreshSession{TokenHash: "current", FamilyID: "family", UserID: "user", TokenVersion: 1, ExpiresAt: now.Add(time.Hour)}
	next := auth.RefreshSession{TokenHash: "next", FamilyID: "family", UserID: "user", TokenVersion: 1, ExpiresAt: now.Add(2 * time.Hour)}
	if err := repo.Save(ctx, current); err != nil {
		t.Fatal(err)
	}
	if err := repo.Rotate(ctx, current.TokenHash, next, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := repo.Rotate(ctx, current.TokenHash, auth.RefreshSession{TokenHash: "replay", FamilyID: "family", UserID: "user", TokenVersion: 1, ExpiresAt: now.Add(3 * time.Hour)}, now.Add(2*time.Minute)); !errors.Is(err, auth.ErrRefreshReused) {
		t.Fatalf("expected refresh reuse detection, got %v", err)
	}
	loaded, err := repo.ByHash(ctx, next.TokenHash)
	if err != nil || loaded.RevokedAt == nil {
		t.Fatalf("expected family revocation: %+v %v", loaded, err)
	}
}
