package redisrepo

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/auth"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTestRepository(t *testing.T) (*Repository, *miniredis.Miniredis) {
	t.Helper()
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return New(client, "test:{auth}:"), server
}

func TestSaveAndLoad(t *testing.T) {
	repo, _ := newTestRepository(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	session := auth.RefreshSession{TokenHash: "hash-one", FamilyID: "family-one", UserID: "user-one", TokenVersion: 4, ExpiresAt: now.Add(time.Hour)}
	if err := repo.Save(context.Background(), session); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.ByHash(context.Background(), session.TokenHash)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.FamilyID != session.FamilyID || loaded.UserID != session.UserID || loaded.TokenVersion != 4 || !loaded.ExpiresAt.Equal(session.ExpiresAt) || loaded.RevokedAt != nil {
		t.Fatalf("unexpected loaded session: %+v", loaded)
	}
}

func TestWeChatStateIsSingleUseAndExpires(t *testing.T) {
	repo, server := newTestRepository(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if err := repo.SaveWeChatState(ctx, "state", "/console", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	path, err := repo.ConsumeWeChatState(ctx, "state", now)
	if err != nil || path != "/console" {
		t.Fatalf("consume: %q %v", path, err)
	}
	if _, err := repo.ConsumeWeChatState(ctx, "state", now); !errors.Is(err, auth.ErrNotFound) {
		t.Fatalf("replay: %v", err)
	}
	if err := repo.SaveWeChatState(ctx, "expired", "/console", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	server.FastForward(2 * time.Minute)
	if _, err := repo.ConsumeWeChatState(ctx, "expired", now.Add(2*time.Minute)); !errors.Is(err, auth.ErrNotFound) {
		t.Fatalf("expiry: %v", err)
	}
}

func TestRotateIsAtomicAndReuseRevokesFamily(t *testing.T) {
	repo, _ := newTestRepository(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	current := auth.RefreshSession{TokenHash: "hash-current", FamilyID: "family", UserID: "user", TokenVersion: 1, ExpiresAt: now.Add(time.Hour)}
	next := auth.RefreshSession{TokenHash: "hash-next", FamilyID: current.FamilyID, UserID: current.UserID, TokenVersion: 1, ExpiresAt: now.Add(2 * time.Hour)}
	if err := repo.Save(ctx, current); err != nil {
		t.Fatal(err)
	}
	if err := repo.Rotate(ctx, current.TokenHash, next, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	old, err := repo.ByHash(ctx, current.TokenHash)
	if err != nil || old.RevokedAt == nil {
		t.Fatalf("old session was not revoked: %+v %v", old, err)
	}
	if _, err := repo.ByHash(ctx, next.TokenHash); err != nil {
		t.Fatal(err)
	}

	attackerNext := auth.RefreshSession{TokenHash: "hash-attacker", FamilyID: current.FamilyID, UserID: current.UserID, TokenVersion: 1, ExpiresAt: now.Add(3 * time.Hour)}
	if err := repo.Rotate(ctx, current.TokenHash, attackerNext, now.Add(2*time.Minute)); !errors.Is(err, auth.ErrRefreshReused) {
		t.Fatalf("expected reuse detection, got %v", err)
	}
	rotated, err := repo.ByHash(ctx, next.TokenHash)
	if err != nil || rotated.RevokedAt == nil {
		t.Fatalf("family was not revoked: %+v %v", rotated, err)
	}
	if _, err := repo.ByHash(ctx, attackerNext.TokenHash); !errors.Is(err, auth.ErrNotFound) {
		t.Fatalf("attacker session should not exist, got %v", err)
	}
}

func TestRevokeAndRevokeFamily(t *testing.T) {
	repo, _ := newTestRepository(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	one := auth.RefreshSession{TokenHash: "one", FamilyID: "family", UserID: "user", TokenVersion: 1, ExpiresAt: now.Add(time.Hour)}
	two := auth.RefreshSession{TokenHash: "two", FamilyID: "family", UserID: "user", TokenVersion: 1, ExpiresAt: now.Add(2 * time.Hour)}
	if err := repo.Save(ctx, one); err != nil {
		t.Fatal(err)
	}
	if err := repo.Rotate(ctx, one.TokenHash, two, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := repo.RevokeFamily(ctx, one.FamilyID, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.ByHash(ctx, two.TokenHash)
	if err != nil || loaded.RevokedAt == nil {
		t.Fatalf("expected revoked family member: %+v %v", loaded, err)
	}
	if err := repo.Revoke(ctx, "missing", now); !errors.Is(err, auth.ErrNotFound) {
		t.Fatalf("expected missing revoke error, got %v", err)
	}
}

func TestSessionKeysExpireWithRefreshTTL(t *testing.T) {
	repo, server := newTestRepository(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	session := auth.RefreshSession{TokenHash: "short-lived", FamilyID: "short-family", UserID: "user", TokenVersion: 1, ExpiresAt: now.Add(time.Second)}
	if err := repo.Save(context.Background(), session); err != nil {
		t.Fatal(err)
	}
	server.FastForward(2 * time.Second)
	if _, err := repo.ByHash(context.Background(), session.TokenHash); !errors.Is(err, auth.ErrNotFound) {
		t.Fatalf("expected expired Redis session, got %v", err)
	}
}

func TestRotateRejectsIdentityChangeAndTokenCollision(t *testing.T) {
	repo, _ := newTestRepository(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	current := auth.RefreshSession{TokenHash: "current-secure", FamilyID: "family-secure", UserID: "user-one", TokenVersion: 7, ExpiresAt: now.Add(time.Hour)}
	if err := repo.Save(ctx, current); err != nil {
		t.Fatal(err)
	}

	identityChange := auth.RefreshSession{TokenHash: "identity-change", FamilyID: current.FamilyID, UserID: "user-two", TokenVersion: current.TokenVersion, ExpiresAt: now.Add(2 * time.Hour)}
	if err := repo.Rotate(ctx, current.TokenHash, identityChange, now.Add(time.Minute)); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("expected identity change rejection, got %v", err)
	}
	loaded, err := repo.ByHash(ctx, current.TokenHash)
	if err != nil || loaded.RevokedAt != nil {
		t.Fatalf("rejected rotation changed current session: %+v %v", loaded, err)
	}

	collision := auth.RefreshSession{TokenHash: "existing-next", FamilyID: current.FamilyID, UserID: current.UserID, TokenVersion: current.TokenVersion, ExpiresAt: now.Add(2 * time.Hour)}
	if err := repo.Save(ctx, collision); err != nil {
		t.Fatal(err)
	}
	if err := repo.Rotate(ctx, current.TokenHash, collision, now.Add(time.Minute)); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("expected token collision rejection, got %v", err)
	}
	loaded, err = repo.ByHash(ctx, current.TokenHash)
	if err != nil || loaded.RevokedAt != nil {
		t.Fatalf("collision rejection changed current session: %+v %v", loaded, err)
	}
}

func TestRotateRejectsInvalidNextSessionBeforeRedis(t *testing.T) {
	repo, _ := newTestRepository(t)
	now := time.Now().UTC()
	invalid := auth.RefreshSession{TokenHash: "next", FamilyID: "family", UserID: "user", TokenVersion: 1, ExpiresAt: now}
	if err := repo.Rotate(context.Background(), "old", invalid, now); !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("expected invalid next session rejection, got %v", err)
	}
}

func TestEmailVerificationChallengeLifecycle(t *testing.T) {
	repo, server := newTestRepository(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	challenge := auth.EmailVerificationChallenge{Email: "private@example.com", CodeHash: "hmac-code", AttemptsRemaining: 2, ExpiresAt: now.Add(5 * time.Minute)}
	if err := repo.SaveEmailVerification(ctx, challenge, time.Minute); err != nil {
		t.Fatal(err)
	}
	for _, key := range server.Keys() {
		if strings.Contains(key, challenge.Email) {
			t.Fatalf("raw email leaked into Redis key %q", key)
		}
	}
	if got := server.HGet(repo.emailVerificationKey(challenge.Email), "code_hash"); got != challenge.CodeHash {
		t.Fatalf("stored wrong code hash %q", got)
	}
	if err := repo.SaveEmailVerification(ctx, challenge, time.Minute); !errors.Is(err, auth.ErrRateLimited) {
		t.Fatalf("expected send cooldown, got %v", err)
	}
	if err := repo.ConsumeEmailVerification(ctx, challenge.Email, "wrong", now, 10*time.Minute); !errors.Is(err, auth.ErrInvalidVerifyCode) {
		t.Fatalf("first wrong code: %v", err)
	}
	if err := repo.ConsumeEmailVerification(ctx, challenge.Email, "wrong", now, 10*time.Minute); !errors.Is(err, auth.ErrVerifyCodeLocked) {
		t.Fatalf("attempt limit: %v", err)
	}
	if err := repo.ConsumeEmailVerification(ctx, challenge.Email, challenge.CodeHash, now, 10*time.Minute); !errors.Is(err, auth.ErrVerifyCodeLocked) {
		t.Fatalf("lockout was not enforced: %v", err)
	}
}

func TestEmailVerificationLockoutBlocksResendUntilExpiry(t *testing.T) {
	repo, server := newTestRepository(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	challenge := auth.EmailVerificationChallenge{Email: "locked@example.com", CodeHash: "hash", AttemptsRemaining: 1, ExpiresAt: now.Add(15 * time.Minute)}
	if err := repo.SaveEmailVerification(ctx, challenge, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := repo.ConsumeEmailVerification(ctx, challenge.Email, "wrong", now, 10*time.Minute); !errors.Is(err, auth.ErrVerifyCodeLocked) {
		t.Fatalf("expected lockout, got %v", err)
	}
	if err := repo.SaveEmailVerification(ctx, challenge, time.Minute); !errors.Is(err, auth.ErrVerifyCodeLocked) {
		t.Fatalf("lockout did not block a replacement challenge: %v", err)
	}
	server.FastForward(10*time.Minute + time.Millisecond)
	challenge.ExpiresAt = time.Now().UTC().Add(5 * time.Minute)
	if err := repo.SaveEmailVerification(ctx, challenge, time.Minute); err != nil {
		t.Fatalf("lockout did not expire: %v", err)
	}
}

func TestEmailVerificationOneTimeExpiryAndFailureCleanup(t *testing.T) {
	repo, server := newTestRepository(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	challenge := auth.EmailVerificationChallenge{Email: "once@example.com", CodeHash: "hash", AttemptsRemaining: 5, ExpiresAt: now.Add(time.Second)}
	if err := repo.SaveEmailVerification(ctx, challenge, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := repo.ConsumeEmailVerification(ctx, challenge.Email, challenge.CodeHash, now, 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := repo.ConsumeEmailVerification(ctx, challenge.Email, challenge.CodeHash, now, 10*time.Minute); !errors.Is(err, auth.ErrInvalidVerifyCode) {
		t.Fatalf("challenge was reusable: %v", err)
	}
	if err := repo.DeleteEmailVerification(ctx, challenge.Email); err != nil {
		t.Fatal(err)
	}
	if err := repo.SaveEmailVerification(ctx, challenge, time.Minute); err != nil {
		t.Fatalf("failure cleanup left cooldown: %v", err)
	}
	server.FastForward(2 * time.Second)
	if err := repo.ConsumeEmailVerification(ctx, challenge.Email, challenge.CodeHash, now.Add(2*time.Second), 10*time.Minute); !errors.Is(err, auth.ErrInvalidVerifyCode) {
		t.Fatalf("expired challenge accepted: %v", err)
	}
}

func TestPasswordResetChallengeLifecycle(t *testing.T) {
	repo, server := newTestRepository(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	first := auth.PasswordResetChallenge{TokenHash: strings.Repeat("a", 64), UserID: "user", Email: "private@example.com", ExpiresAt: now.Add(time.Hour)}
	if err := repo.SavePasswordReset(ctx, first, time.Second); err != nil {
		t.Fatal(err)
	}
	for _, key := range server.Keys() {
		if strings.Contains(key, first.Email) {
			t.Fatalf("raw email leaked into Redis key %q", key)
		}
	}
	if err := repo.SavePasswordReset(ctx, first, time.Second); !errors.Is(err, auth.ErrRateLimited) {
		t.Fatalf("expected reset cooldown, got %v", err)
	}
	server.FastForward(2 * time.Second)
	second := auth.PasswordResetChallenge{TokenHash: strings.Repeat("b", 64), UserID: first.UserID, Email: first.Email, ExpiresAt: now.Add(2 * time.Hour)}
	if err := repo.SavePasswordReset(ctx, second, time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ConsumePasswordReset(ctx, first.TokenHash, now.Add(2*time.Second)); !errors.Is(err, auth.ErrInvalidResetToken) {
		t.Fatalf("older reset token survived: %v", err)
	}
	loaded, err := repo.ConsumePasswordReset(ctx, second.TokenHash, now.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.UserID != second.UserID || loaded.Email != second.Email {
		t.Fatalf("unexpected reset challenge: %+v", loaded)
	}
	if _, err := repo.ConsumePasswordReset(ctx, second.TokenHash, now.Add(2*time.Second)); !errors.Is(err, auth.ErrInvalidResetToken) {
		t.Fatalf("reset token was reusable: %v", err)
	}
}

func TestPasswordResetConcurrentConsumeAndFailureCleanup(t *testing.T) {
	repo, _ := newTestRepository(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	challenge := auth.PasswordResetChallenge{TokenHash: strings.Repeat("c", 64), UserID: "user", Email: "concurrent@example.com", ExpiresAt: now.Add(time.Hour)}
	if err := repo.SavePasswordReset(ctx, challenge, time.Minute); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := repo.ConsumePasswordReset(ctx, challenge.TokenHash, now)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	successes, invalid := 0, 0
	for err := range results {
		if err == nil {
			successes++
		} else if errors.Is(err, auth.ErrInvalidResetToken) {
			invalid++
		} else {
			t.Fatalf("unexpected consume error: %v", err)
		}
	}
	if successes != 1 || invalid != 1 {
		t.Fatalf("expected one success and one rejection, got success=%d invalid=%d", successes, invalid)
	}

	cleanup := auth.PasswordResetChallenge{TokenHash: strings.Repeat("d", 64), UserID: "user", Email: "cleanup@example.com", ExpiresAt: now.Add(time.Hour)}
	if err := repo.SavePasswordReset(ctx, cleanup, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeletePasswordReset(ctx, cleanup.TokenHash); err != nil {
		t.Fatal(err)
	}
	if err := repo.SavePasswordReset(ctx, cleanup, time.Minute); err != nil {
		t.Fatalf("delivery cleanup left reset cooldown or active pointer: %v", err)
	}
}
