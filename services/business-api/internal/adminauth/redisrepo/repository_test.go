package redisrepo

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/adminauth"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTestRepository(t *testing.T, now time.Time) (*Repository, *miniredis.Miniredis) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	repository := New(client, "test:admin:")
	repository.now = func() time.Time { return now }
	return repository, server
}

func TestChallengeTTLAndAtomicConsumption(t *testing.T) {
	now := time.Date(2026, 7, 20, 15, 0, 0, 0, time.UTC)
	repository, server := newTestRepository(t, now)
	ctx := context.Background()
	challenge := adminauth.Challenge{
		TokenHash: "challenge-hash",
		UserID:    "admin-1",
		Stage:     adminauth.ChallengeMFAVerification,
		CreatedAt: now,
		ExpiresAt: now.Add(2 * time.Minute),
	}

	if err := repository.SaveChallenge(ctx, challenge); err != nil {
		t.Fatal(err)
	}
	if ttl := server.TTL(repository.challengeKey(challenge.TokenHash)); ttl != 2*time.Minute {
		t.Fatalf("challenge ttl: %v", ttl)
	}
	if err := repository.ConsumeChallenge(ctx, challenge.TokenHash); err != nil {
		t.Fatalf("consume challenge: %v", err)
	}
	if err := repository.ConsumeChallenge(ctx, challenge.TokenHash); !errors.Is(err, adminauth.ErrChallengeInvalid) {
		t.Fatalf("challenge replay: %v", err)
	}

	challenge.TokenHash = "expired-hash"
	challenge.ExpiresAt = now.Add(time.Second)
	if err := repository.SaveChallenge(ctx, challenge); err != nil {
		t.Fatal(err)
	}
	server.FastForward(2 * time.Second)
	if _, err := repository.ByChallengeHash(ctx, challenge.TokenHash); !errors.Is(err, adminauth.ErrChallengeInvalid) {
		t.Fatalf("expired challenge: %v", err)
	}
}

func TestRefreshRotationCreatesReuseTombstone(t *testing.T) {
	now := time.Date(2026, 7, 20, 15, 0, 0, 0, time.UTC)
	repository, server := newTestRepository(t, now)
	ctx := context.Background()
	current := adminauth.RefreshSession{
		TokenHash:       "old-hash",
		FamilyID:        "family-1",
		UserID:          "admin-1",
		TokenVersion:    4,
		Role:            "admin",
		AuthenticatedAt: now,
		ExpiresAt:       now.Add(time.Hour),
	}
	next := current
	next.TokenHash = "next-hash"

	if err := repository.SaveSession(ctx, current); err != nil {
		t.Fatal(err)
	}
	if err := repository.RotateSession(ctx, current.TokenHash, next, now); err != nil {
		t.Fatalf("rotate session: %v", err)
	}
	if _, err := repository.ByRefreshHash(ctx, current.TokenHash); !errors.Is(err, adminauth.ErrRefreshReused) {
		t.Fatalf("old refresh lookup: %v", err)
	}
	stored, err := repository.ByRefreshHash(ctx, next.TokenHash)
	if err != nil || stored.FamilyID != current.FamilyID {
		t.Fatalf("next refresh lookup: value=%#v err=%v", stored, err)
	}
	if !server.Exists(repository.usedKey(current.TokenHash)) {
		t.Fatal("refresh reuse tombstone was not created")
	}
	if err := repository.RotateSession(ctx, current.TokenHash, next, now); !errors.Is(err, adminauth.ErrRefreshReused) {
		t.Fatalf("refresh reuse: %v", err)
	}
}
